package dice

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const deckAITestParser = `{"code":"function convert(source, meta) { return {\"roll\": source.split(/\\n/).filter(Boolean)}; }","notes":"","detectedFormat":"text","error":""}`

func newDeckAITestManager(t *testing.T) *DeckAIManager {
	t.Helper()
	m := NewDeckAIManager(t.TempDir())
	t.Cleanup(m.Close)
	return m
}

func setupDeckAITestModel(t *testing.T, m *DeckAIManager, baseURL string) (string, string) {
	t.Helper()
	view, err := m.UpsertProvider(DeckAIProviderInput{
		Name: "test", BaseURL: baseURL, APIKey: "sk-test", TimeoutSec: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	pid := view.Providers[0].ID
	view, err = m.UpsertPreset(DeckAIPresetInput{ProviderID: pid, Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}
	return pid, view.Presets[0].ID
}

func waitDeckAIJobStatus(t *testing.T, m *DeckAIManager, id string, want ...string) *DeckAIJobMeta {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		job := m.Job(id)
		if job == nil {
			t.Fatalf("job %s disappeared", id)
		}
		meta := job.MetaSnapshot()
		for _, status := range want {
			if meta.Status == status {
				return meta
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	meta := m.Job(id).MetaSnapshot()
	t.Fatalf("job %s status = %s (err=%s), want %v", id, meta.Status, meta.Error, want)
	return nil
}

func TestDeckAIConvertRejectsOversizeDecodedSource(t *testing.T) {
	m := newDeckAITestManager(t)
	setupDeckAITestModel(t, m, "http://127.0.0.1:1/v1")
	id, err := newDeckAIJobID()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.jobsDir, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	source := bytes.Repeat([]byte("a"), deckAISandboxMaxSource+1)
	if err := os.WriteFile(filepath.Join(dir, "source.txt"), source, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	meta := &DeckAIJobMeta{
		ID: id, Status: DeckAIJobStatusNeedAI, CreatedAt: now, UpdatedAt: now,
		SourceName: "big.txt", SourceSize: int64(len(source)),
		Candidates: []*DeckAICandidate{{Index: 0, Name: "big.txt", Path: "source.txt"}},
	}
	if err := writeDeckAIJobMeta(dir, meta); err != nil {
		t.Fatal(err)
	}
	m.jobsMu.Lock()
	m.jobs[id] = &DeckAIJob{ID: id, Dir: dir, Meta: meta}
	m.jobsMu.Unlock()

	wantLimit := fmt.Sprintf("%dKB", m.Snapshot().Limits.MaxSourceKB)
	if _, err := m.Convert(id); err == nil || !strings.Contains(err.Error(), wantLimit) {
		t.Fatalf("err = %v, want decoded source limit %s", err, wantLimit)
	}
}

func TestDeckAIConvertRunsToDone(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	srv := newDeckAITestChatServer(t, deckAITestParser)
	defer srv.Close()

	m := newDeckAITestManager(t)
	setupDeckAITestModel(t, m, srv.URL+"/v1")
	job, err := importDeckAIString(t, m, "x.txt", "a\nb")
	if err != nil {
		t.Fatal(err)
	}
	if job.MetaSnapshot().Status != DeckAIJobStatusNeedAI {
		t.Fatalf("import status = %s", job.MetaSnapshot().Status)
	}
	if _, err := m.Convert(job.ID); err != nil {
		t.Fatal(err)
	}
	meta := waitDeckAIJobStatus(t, m, job.ID, DeckAIJobStatusDone, DeckAIJobStatusFailed)
	if meta.Status != DeckAIJobStatusDone {
		t.Fatalf("job failed: %s", meta.Error)
	}
	if meta.Groups != 1 || meta.Items != 2 {
		t.Fatalf("groups/items = %d/%d", meta.Groups, meta.Items)
	}
	if meta.Model == nil || meta.Model.Model != "test-model" {
		t.Fatalf("model = %+v", meta.Model)
	}
	payload, err := os.ReadFile(filepath.Join(job.Dir, "result.payload"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"roll"`) {
		t.Fatalf("payload = %s", payload)
	}
	if _, err := os.Stat(filepath.Join(job.Dir, "parser.js")); err != nil {
		t.Fatal("parser.js should be saved")
	}
}

func TestDeckAICancelRunning(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	m := newDeckAITestManager(t)
	setupDeckAITestModel(t, m, srv.URL+"/v1")
	job, err := importDeckAIString(t, m, "x.txt", "a\nb")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Convert(job.ID); err != nil {
		t.Fatal(err)
	}
	waitDeckAIJobStatus(t, m, job.ID, DeckAIJobStatusRunning)
	meta, err := m.Cancel(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Status != DeckAIJobStatusCancelled {
		t.Fatalf("status = %s", meta.Status)
	}
	// 等 runner 收尾，状态不能被改回 failed。
	time.Sleep(200 * time.Millisecond)
	final := m.Job(job.ID).MetaSnapshot()
	if final.Status != DeckAIJobStatusCancelled {
		t.Fatalf("final status = %s", final.Status)
	}
}

func TestDeckAIRetryAfterFailure(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	var fail atomic.Bool
	fail.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(deckAITestChatResponse(deckAITestParser))
	}))
	defer srv.Close()

	m := newDeckAITestManager(t)
	setupDeckAITestModel(t, m, srv.URL+"/v1")
	job, err := importDeckAIString(t, m, "x.txt", "a\nb")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Convert(job.ID); err != nil {
		t.Fatal(err)
	}
	meta := waitDeckAIJobStatus(t, m, job.ID, DeckAIJobStatusFailed)
	if meta.Model == nil {
		t.Fatal("failed job should keep model info")
	}

	fail.Store(false)
	if _, err := m.Retry(job.ID); err != nil {
		t.Fatal(err)
	}
	meta = waitDeckAIJobStatus(t, m, job.ID, DeckAIJobStatusDone, DeckAIJobStatusFailed)
	if meta.Status != DeckAIJobStatusDone {
		t.Fatalf("retry failed: %s", meta.Error)
	}
}

func TestDeckAIRetryRejectsDeletedProvider(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	m := newDeckAITestManager(t)
	pid, mid := setupDeckAITestModel(t, m, srv.URL+"/v1")
	job, err := importDeckAIString(t, m, "x.txt", "a\nb")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Convert(job.ID); err != nil {
		t.Fatal(err)
	}
	waitDeckAIJobStatus(t, m, job.ID, DeckAIJobStatusFailed)
	if _, err := m.DeletePreset(mid); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DeleteProvider(pid); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Retry(job.ID); err == nil || !strings.Contains(err.Error(), "原模型配置已删除") {
		t.Fatalf("retry should fail after provider deleted, got %v", err)
	}
}

func TestDeckAIReloadMarksInterrupted(t *testing.T) {
	dir := t.TempDir()
	m := NewDeckAIManager(dir)
	t.Cleanup(m.Close)
	id, err := newDeckAIJobID()
	if err != nil {
		t.Fatal(err)
	}
	jobDir := filepath.Join(m.jobsDir, id)
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := &DeckAIJobMeta{
		ID: id, Status: DeckAIJobStatusRunning, Stage: DeckAIStageCallingModel,
		CreatedAt: time.Now(), UpdatedAt: time.Now(), SourceName: "x.txt",
	}
	if err := writeDeckAIJobMeta(jobDir, meta); err != nil {
		t.Fatal(err)
	}

	m2 := NewDeckAIManager(dir)
	t.Cleanup(m2.Close)
	loaded := m2.Job(id)
	if loaded == nil {
		t.Fatal("job not loaded")
	}
	if got := loaded.MetaSnapshot().Status; got != DeckAIJobStatusInterrupted {
		t.Fatalf("status = %s, want interrupted", got)
	}
}

func TestDeckAIDeleteJob(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	srv := newDeckAITestChatServer(t, deckAITestParser)
	defer srv.Close()

	m := newDeckAITestManager(t)
	setupDeckAITestModel(t, m, srv.URL+"/v1")
	job, err := importDeckAIString(t, m, "x.txt", "a\nb")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Convert(job.ID); err != nil {
		t.Fatal(err)
	}
	waitDeckAIJobStatus(t, m, job.ID, DeckAIJobStatusDone, DeckAIJobStatusFailed)
	if err := m.DeleteJob(job.ID); err != nil {
		t.Fatal(err)
	}
	if m.Job(job.ID) != nil {
		t.Fatal("job still in manager")
	}
	if _, err := os.Stat(job.Dir); !os.IsNotExist(err) {
		t.Fatal("job dir should be removed")
	}
}

func TestDeckAISelectCandidate(t *testing.T) {
	zipData := makeDeckAITestZip(t, []deckAITestZipEntry{
		{name: "deck.json", data: []byte(deckAIDiceJSON)},
		{name: "notes.txt", data: []byte("a\nb")},
	})
	m := newDeckAITestManager(t)
	job, err := m.Import(bytes.NewReader(zipData), "bundle.zip", int64(len(zipData)))
	if err != nil {
		t.Fatal(err)
	}
	meta := job.MetaSnapshot()
	if meta.Status != DeckAIJobStatusReady {
		t.Fatalf("status = %s; precheck = %+v", meta.Status, meta.Precheck)
	}
	// 默认选 deck.json（score 50）；切到 notes.txt 后变 need_ai。
	notesIndex := -1
	for _, c := range meta.Candidates {
		if c.Name == "notes.txt" {
			notesIndex = c.Index
		}
	}
	if notesIndex < 0 {
		t.Fatal("notes.txt candidate missing")
	}
	meta, err = m.SelectCandidate(job.ID, notesIndex)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Status != DeckAIJobStatusNeedAI {
		t.Fatalf("status = %s, want need_ai", meta.Status)
	}
	if meta.CandidateIndex != notesIndex {
		t.Fatalf("candidate index = %d, want %d", meta.CandidateIndex, notesIndex)
	}
}

func TestBuildDeckAIBundle(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	srv := newDeckAITestChatServer(t, deckAITestParser)
	defer srv.Close()

	zipData := makeDeckAITestZip(t, []deckAITestZipEntry{
		{name: "deck.txt", data: []byte("a\nb")},
		{name: "assets/images/pic.png", data: []byte{0x89, 'P', 'N', 'G', 0, 0}},
		{name: "assets/images/extra.json", data: []byte(`{"x":["1"]}`)},
		{name: "info.yaml", data: []byte("name: x\n")},
		{name: "notes", data: []byte("no extension")},
		{name: "sub.deck", data: []byte("PK")},
		{name: "readme.txt", data: []byte("readme")},
	})
	m := newDeckAITestManager(t)
	setupDeckAITestModel(t, m, srv.URL+"/v1")
	job, err := m.Import(bytes.NewReader(zipData), "bundle.zip", int64(len(zipData)))
	if err != nil {
		t.Fatal(err)
	}
	meta := job.MetaSnapshot()
	if meta.Status != DeckAIJobStatusNeedAI {
		t.Fatalf("status = %s; precheck = %+v", meta.Status, meta.Precheck)
	}
	if _, err := m.Convert(job.ID); err != nil {
		t.Fatal(err)
	}
	waitDeckAIJobStatus(t, m, job.ID, DeckAIJobStatusDone)

	bundle, filename, err := BuildDeckAIBundle(job)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(filename, ".deck") {
		t.Fatalf("filename = %s", filename)
	}
	reader, err := zip.NewReader(bytes.NewReader(bundle), int64(len(bundle)))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range reader.File {
		names[f.Name] = true
		if f.Name == "deck.json" {
			data, err := readZipFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), "roll") {
				t.Fatalf("result content = %s", data)
			}
		}
	}
	if !names["deck.json"] {
		t.Fatalf("result file missing: %v", names)
	}
	if !names["assets/images/pic.png"] || !names["info.yaml"] {
		t.Fatalf("resources missing: %v", names)
	}
	for _, excluded := range []string{"deck.txt", "assets/images/extra.json", "notes", "sub.deck"} {
		if names[excluded] {
			t.Fatalf("%s should be excluded: %v", excluded, names)
		}
	}
}

func readZipFile(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(io.LimitReader(rc, 1<<20))
}

func TestDeckAIModelSnapshotIsolation(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	srv := newDeckAITestChatServer(t, deckAITestParser)
	defer srv.Close()

	m := newDeckAITestManager(t)
	pid, _ := setupDeckAITestModel(t, m, srv.URL+"/v1")
	job, err := importDeckAIString(t, m, "x.txt", "a\nb")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Convert(job.ID); err != nil {
		t.Fatal(err)
	}
	// 运行中切换模型不影响任务快照。
	if _, err := m.UpsertProvider(DeckAIProviderInput{
		ID: pid, Name: "renamed", BaseURL: srv.URL + "/v1", TimeoutSec: 10,
	}); err != nil {
		t.Fatal(err)
	}
	meta := waitDeckAIJobStatus(t, m, job.ID, DeckAIJobStatusDone, DeckAIJobStatusFailed)
	if meta.Status != DeckAIJobStatusDone {
		t.Fatalf("job failed: %s", meta.Error)
	}
	if meta.Model == nil || meta.Model.ProviderName != "test" {
		t.Fatalf("model snapshot changed: %+v", meta.Model)
	}
}
