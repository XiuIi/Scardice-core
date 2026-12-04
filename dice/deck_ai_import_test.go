package dice

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	textunicode "golang.org/x/text/encoding/unicode"
)

func TestDeckAIImportUsesConfiguredUploadLimit(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	m.mu.Lock()
	m.config.Limits.MaxUploadMB = 1
	m.mu.Unlock()
	if _, err := m.Import(strings.NewReader("x"), "x.txt", 2<<20); err == nil || !strings.Contains(err.Error(), "1MB") {
		t.Fatalf("err = %v, want 1MB upload limit", err)
	}
}

func importDeckAIString(t *testing.T, m *DeckAIManager, name, content string) (*DeckAIJob, error) {
	t.Helper()
	return m.Import(strings.NewReader(content), name, int64(len(content)))
}

type deckAITestZipEntry struct {
	name    string
	data    []byte
	flags   uint16
	symlink bool
}

func makeDeckAITestZip(t *testing.T, entries []deckAITestZipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.flags != 0 {
			h.Flags = e.flags
		}
		if e.symlink {
			h.SetMode(os.ModeSymlink | 0o777)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", e.name, err)
		}
		if _, err := f.Write(e.data); err != nil {
			t.Fatalf("write zip entry %s: %v", e.name, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

const deckAIDiceJSON = `{"_title":["测试牌堆"],"roll":["1","2"]}`

const deckAISinaNyaYAML = `name: 测试牌堆
command: roll
default:
  - "1"
  - "2"
`

func TestImportDiceJSONReady(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	job, err := importDeckAIString(t, m, "deck.json", deckAIDiceJSON)
	if err != nil {
		t.Fatal(err)
	}
	meta := job.MetaSnapshot()
	if meta.Status != DeckAIJobStatusReady {
		t.Fatalf("status = %s, want ready; precheck = %+v", meta.Status, meta.Precheck)
	}
	if meta.Precheck.SelectedFormat != "Dice!" {
		t.Fatalf("format = %s", meta.Precheck.SelectedFormat)
	}
	if meta.Precheck.Groups != 1 || meta.Precheck.Items != 2 {
		t.Fatalf("groups/items = %d/%d, want 1/2", meta.Precheck.Groups, meta.Precheck.Items)
	}
	if meta.ResultName != "deck.json" || meta.ResultExt != ".json" {
		t.Fatalf("result = %s / %s", meta.ResultName, meta.ResultExt)
	}
	payload, err := os.ReadFile(job.Dir + "/result.payload")
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != deckAIDiceJSON {
		t.Fatal("ready payload should be the normalized source")
	}
}

func TestImportSinaNyaYAMLNotStolenByHJSON(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	job, err := importDeckAIString(t, m, "deck.yaml", deckAISinaNyaYAML)
	if err != nil {
		t.Fatal(err)
	}
	meta := job.MetaSnapshot()
	if meta.Status != DeckAIJobStatusReady {
		t.Fatalf("status = %s; precheck = %+v", meta.Status, meta.Precheck)
	}
	if meta.Precheck.SelectedFormat != "SinaNya" {
		t.Fatalf("format = %s, want SinaNya (must not be stolen by HJSON/Dice)", meta.Precheck.SelectedFormat)
	}
}

func TestImportGB18030(t *testing.T) {
	encoded, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(deckAIDiceJSON))
	if err != nil {
		t.Fatal(err)
	}
	m := NewDeckAIManager(t.TempDir())
	job, err := m.Import(bytes.NewReader(encoded), "gbk.json", int64(len(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	meta := job.MetaSnapshot()
	if meta.Status != DeckAIJobStatusReady {
		t.Fatalf("status = %s; precheck = %+v", meta.Status, meta.Precheck)
	}
	if meta.Encoding != "GB18030" || !meta.Converted {
		t.Fatalf("encoding = %s converted = %v", meta.Encoding, meta.Converted)
	}
	source, err := os.ReadFile(job.Dir + "/source.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(source) != deckAIDiceJSON {
		t.Fatal("source.txt should be converted to UTF-8")
	}
}

func TestImportUTF16(t *testing.T) {
	encoded, err := textunicode.UTF16(textunicode.LittleEndian, textunicode.UseBOM).NewEncoder().Bytes([]byte(deckAIDiceJSON))
	if err != nil {
		t.Fatal(err)
	}
	m := NewDeckAIManager(t.TempDir())
	job, err := m.Import(bytes.NewReader(encoded), "utf16.json", int64(len(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	meta := job.MetaSnapshot()
	if meta.Status != DeckAIJobStatusReady {
		t.Fatalf("status = %s; precheck = %+v", meta.Status, meta.Precheck)
	}
	if meta.Encoding != "UTF-16 LE" || !meta.Converted {
		t.Fatalf("encoding = %s converted = %v", meta.Encoding, meta.Converted)
	}
}

func TestImportPlainTextNeedsAI(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	job, err := importDeckAIString(t, m, "notes.txt", "这不是任何已知牌堆格式\n只是一段文本")
	if err != nil {
		t.Fatal(err)
	}
	meta := job.MetaSnapshot()
	if meta.Status != DeckAIJobStatusNeedAI {
		t.Fatalf("status = %s, want need_ai", meta.Status)
	}
	if len(meta.Precheck.Attempts) == 0 {
		t.Fatal("precheck should record attempts")
	}
}

func TestImportZipPrefersJSONCandidate(t *testing.T) {
	zipData := makeDeckAITestZip(t, []deckAITestZipEntry{
		{name: "readme.txt", data: []byte("readme")},
		{name: "a.txt", data: []byte("plain text")},
		{name: "nested/deck.json", data: []byte(deckAIDiceJSON)},
		{name: "assets/images/pic.png", data: []byte{0x89, 'P', 'N', 'G', 0, 0}},
		{name: "__MACOSX/._deck.json", data: []byte("junk")},
	})
	m := NewDeckAIManager(t.TempDir())
	job, err := m.Import(bytes.NewReader(zipData), "bundle.zip", int64(len(zipData)))
	if err != nil {
		t.Fatal(err)
	}
	meta := job.MetaSnapshot()
	if meta.Status != DeckAIJobStatusReady {
		t.Fatalf("status = %s; precheck = %+v", meta.Status, meta.Precheck)
	}
	if meta.Candidates[0].Name != "deck.json" {
		t.Fatalf("top candidate = %s, want deck.json; candidates = %+v", meta.Candidates[0].Name, meta.Candidates)
	}
}

func TestImportZipOnlyInfoYAMLRejected(t *testing.T) {
	zipData := makeDeckAITestZip(t, []deckAITestZipEntry{
		{name: "info.yaml", data: []byte("name: x\n")},
	})
	m := NewDeckAIManager(t.TempDir())
	if _, err := m.Import(bytes.NewReader(zipData), "bundle.zip", int64(len(zipData))); err == nil {
		t.Fatal("zip with only info.yaml should have no candidates")
	}
}

func TestImportZipPathTraversalRejected(t *testing.T) {
	cases := []string{
		"../evil.txt",
		"/abs.txt",
		"C:/evil.txt",
		"a/../../evil.txt",
	}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			zipData := makeDeckAITestZip(t, []deckAITestZipEntry{
				{name: name, data: []byte("x")},
			})
			m := NewDeckAIManager(t.TempDir())
			if _, err := m.Import(bytes.NewReader(zipData), "bundle.zip", int64(len(zipData))); err == nil {
				t.Fatalf("path %q should be rejected", name)
			}
		})
	}
}

func TestImportZipSymlinkRejected(t *testing.T) {
	zipData := makeDeckAITestZip(t, []deckAITestZipEntry{
		{name: "link", data: []byte("../../etc/passwd"), symlink: true},
	})
	m := NewDeckAIManager(t.TempDir())
	if _, err := m.Import(bytes.NewReader(zipData), "bundle.zip", int64(len(zipData))); err == nil {
		t.Fatal("symlink entry should be rejected")
	}
}

func TestImportZipEncryptedRejected(t *testing.T) {
	zipData := makeDeckAITestZip(t, []deckAITestZipEntry{
		{name: "secret.txt", data: []byte("x"), flags: 1},
	})
	m := NewDeckAIManager(t.TempDir())
	if _, err := m.Import(bytes.NewReader(zipData), "bundle.zip", int64(len(zipData))); err == nil {
		t.Fatal("encrypted entry should be rejected")
	}
}

func TestImportZipDuplicatePathRejected(t *testing.T) {
	zipData := makeDeckAITestZip(t, []deckAITestZipEntry{
		{name: "a.txt", data: []byte("1")},
		{name: "a.txt", data: []byte("2")},
	})
	m := NewDeckAIManager(t.TempDir())
	if _, err := m.Import(bytes.NewReader(zipData), "bundle.zip", int64(len(zipData))); err == nil {
		t.Fatal("duplicate path should be rejected")
	}
}

func TestImportZipEntryCountLimit(t *testing.T) {
	entries := make([]deckAITestZipEntry, 0, deckAIEntryMaxCount+1)
	for i := 0; i <= deckAIEntryMaxCount; i++ {
		entries = append(entries, deckAITestZipEntry{
			name: fmt.Sprintf("f%03d.txt", i),
			data: []byte("x"),
		})
	}
	zipData := makeDeckAITestZip(t, entries)
	m := NewDeckAIManager(t.TempDir())
	if _, err := m.Import(bytes.NewReader(zipData), "bundle.zip", int64(len(zipData))); err == nil {
		t.Fatal("too many entries should be rejected")
	}
}

func TestImportZipEntrySizeLimit(t *testing.T) {
	zipData := makeDeckAITestZip(t, []deckAITestZipEntry{
		{name: "big.txt", data: []byte(strings.Repeat("a", deckAIEntryMaxBytes+1))},
	})
	m := NewDeckAIManager(t.TempDir())
	if _, err := m.Import(bytes.NewReader(zipData), "bundle.zip", int64(len(zipData))); err == nil {
		t.Fatal("entry over 8MB should be rejected")
	}
}

func TestImportXLSXShellRejected(t *testing.T) {
	zipData := makeDeckAITestZip(t, []deckAITestZipEntry{
		{name: "[Content_Types].xml", data: []byte(`<?xml version="1.0"?><Types/>`)},
		{name: "xl/workbook.xml", data: []byte(`<workbook/>`)},
	})
	m := NewDeckAIManager(t.TempDir())
	if _, err := m.Import(bytes.NewReader(zipData), "book.xlsx", int64(len(zipData))); err == nil {
		t.Fatal("xlsx shell should be rejected")
	}
}

func TestImportEmptyFileNeedsAI(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	job, err := importDeckAIString(t, m, "empty.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if status := job.MetaSnapshot().Status; status != DeckAIJobStatusNeedAI {
		t.Fatalf("status = %s, want need_ai", status)
	}
}

func TestImportInfoNameRenamedForSinaNya(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	job, err := importDeckAIString(t, m, "info.txt", deckAISinaNyaYAML)
	if err != nil {
		t.Fatal(err)
	}
	meta := job.MetaSnapshot()
	if meta.Status != DeckAIJobStatusReady {
		t.Fatalf("status = %s; precheck = %+v", meta.Status, meta.Precheck)
	}
	if meta.Precheck.SelectedFormat != "SinaNya" {
		t.Fatalf("format = %s", meta.Precheck.SelectedFormat)
	}
	if meta.ResultName != "info-deck.yaml" {
		t.Fatalf("result name = %s, want info-deck.yaml", meta.ResultName)
	}
}
