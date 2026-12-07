package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"

	"Scardice-core/dice"
	"Scardice-core/model"
	"Scardice-core/utils/constant"
)

func callStoryDelLog(t *testing.T, query, token string) (int, []byte) {
	t.Helper()

	e := echo.New()
	req := httptest.NewRequest(http.MethodDelete, "/sd-api/story/log?"+query, nil)
	if token != "" {
		req.Header.Set("Token", token)
	}
	rec := httptest.NewRecorder()
	if err := storyDelLog(e.NewContext(req, rec)); err != nil {
		t.Fatalf("storyDelLog() error = %v", err)
	}
	return rec.Code, rec.Body.Bytes()
}

func storyLogRowCount(t *testing.T, groupID, name string) int64 {
	t.Helper()

	db := myDice.DBOperator.GetLogDB(constant.WRITE)
	var count int64
	if err := db.Model(&model.LogInfo{}).Where("group_id = ? AND name = ?", groupID, name).Count(&count).Error; err != nil {
		t.Fatalf("count log rows: %v", err)
	}
	return count
}

func setTestGroupLogState(t *testing.T, groupID string, logID uint64, name string, on bool) {
	t.Helper()

	if myDice.ImSession == nil {
		myDice.ImSession = &dice.IMSession{}
	}
	if myDice.ImSession.ServiceAtNew == nil {
		myDice.ImSession.ServiceAtNew = new(dice.SyncMap[string, *dice.GroupInfo])
	}
	group := &dice.GroupInfo{GroupID: groupID}
	group.SetLogState(logID, name, on)
	myDice.ImSession.ServiceAtNew.Store(groupID, group)
}

func TestStoryDelLogRejectsActiveLog(t *testing.T) {
	token := newStoryBrowseTestDice(t)
	setTestGroupLogState(t, "g1", 1, "团", true)

	status, body := callStoryDelLog(t, "groupId=g1&name=%E5%9B%A2", token)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", status, body)
	}
	var resp struct {
		Result bool   `json:"result"`
		Err    string `json:"err"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode response: %v, body = %s", err, body)
	}
	if resp.Result {
		t.Fatalf("result = true, want refusal, body = %s", body)
	}
	if resp.Err == "" {
		t.Fatalf("err is empty, want .log off hint, body = %s", body)
	}
	if got := storyLogRowCount(t, "g1", "团"); got != 1 {
		t.Fatalf("active log rows = %d, want 1 (must not be deleted)", got)
	}
}

func TestStoryDelLogAllowsAfterLogOff(t *testing.T) {
	token := newStoryBrowseTestDice(t)
	setTestGroupLogState(t, "g1", 1, "团", false)

	status, body := callStoryDelLog(t, "groupId=g1&name=%E5%9B%A2", token)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", status, body)
	}
	if strings.TrimSpace(string(body)) != "true" {
		t.Fatalf("body = %s, want true", body)
	}
	if got := storyLogRowCount(t, "g1", "团"); got != 0 {
		t.Fatalf("log rows = %d, want 0", got)
	}
}

func TestStoryDelLogAllowsOtherLogWhileRecording(t *testing.T) {
	token := newStoryBrowseTestDice(t)
	db := myDice.DBOperator.GetLogDB(constant.WRITE)
	oldLog := &model.LogInfo{Name: "旧日志", GroupID: "g1", CreatedAt: 1, UpdatedAt: 1}
	if err := db.Create(oldLog).Error; err != nil {
		t.Fatalf("create old log: %v", err)
	}
	setTestGroupLogState(t, "g1", 1, "团", true)

	status, body := callStoryDelLog(t, "groupId=g1&name=%E6%97%A7%E6%97%A5%E5%BF%97", token)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", status, body)
	}
	if strings.TrimSpace(string(body)) != "true" {
		t.Fatalf("body = %s, want true", body)
	}
	if got := storyLogRowCount(t, "g1", "旧日志"); got != 0 {
		t.Fatalf("old log rows = %d, want 0", got)
	}
	if got := storyLogRowCount(t, "g1", "团"); got != 1 {
		t.Fatalf("active log rows = %d, want 1", got)
	}
}
