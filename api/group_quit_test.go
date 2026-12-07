package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"

	"Scardice-core/dice"
)

func newGroupQuitTestDice(t *testing.T, endpoints []*dice.EndPointInfo) string {
	t.Helper()

	manager := &dice.DiceManager{}
	token := "group-quit-test-token"
	manager.AccessTokens.Store(token, true)
	imSession := &dice.IMSession{
		ServiceAtNew: new(dice.SyncMap[string, *dice.GroupInfo]),
		EndPoints:    endpoints,
	}
	imSession.ServiceAtNew.Store("QQ-Group:test", &dice.GroupInfo{GroupID: "QQ-Group:test"})
	testDice := &dice.Dice{
		Parent:    manager,
		ImSession: imSession,
	}
	manager.Dice = []*dice.Dice{testDice}

	previousDice, previousManager := myDice, dm
	t.Cleanup(func() { myDice, dm = previousDice, previousManager })
	myDice, dm = testDice, manager
	return token
}

func callGroupQuit(t *testing.T, token string) (int, map[string]any) {
	t.Helper()

	e := echo.New()
	body := `{"groupId":"QQ-Group:test","diceId":"QQ:1","silence":true,"extraText":"NO"}`
	req := httptest.NewRequest(http.MethodPost, "/sd-api/group/quit_one", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Token", token)
	rec := httptest.NewRecorder()
	if err := groupQuit(e.NewContext(req, rec)); err != nil {
		t.Fatalf("groupQuit() error = %v", err)
	}
	var resp map[string]any
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v, body = %s", err, rec.Body.String())
		}
	}
	return rec.Code, resp
}

func TestGroupQuitRejectsMissingGroup(t *testing.T) {
	token := newGroupQuitTestDice(t, nil)
	myDice.ImSession.ServiceAtNew.Delete("QQ-Group:test")

	status, resp := callGroupQuit(t, token)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if resp["result"] != false || resp["err"] == "" {
		t.Fatalf("response = %v, want result:false with err", resp)
	}
}

func TestGroupQuitRejectsMissingEndpoint(t *testing.T) {
	token := newGroupQuitTestDice(t, nil)

	_, resp := callGroupQuit(t, token)
	if resp["result"] != false || resp["err"] == "" {
		t.Fatalf("response = %v, want result:false with err", resp)
	}
}

func TestGroupQuitRejectsDisabledEndpoint(t *testing.T) {
	token := newGroupQuitTestDice(t, []*dice.EndPointInfo{{
		EndPointInfoBase: dice.EndPointInfoBase{UserID: "QQ:1", Enable: false, State: dice.StateConnected},
		Adapter:          &dice.PlatformAdapterHTTP{},
	}})

	_, resp := callGroupQuit(t, token)
	if resp["result"] != false || resp["err"] == "" {
		t.Fatalf("response = %v, want result:false with err", resp)
	}
}

func TestGroupQuitRejectsDisconnectedEndpoint(t *testing.T) {
	token := newGroupQuitTestDice(t, []*dice.EndPointInfo{{
		EndPointInfoBase: dice.EndPointInfoBase{UserID: "QQ:1", Enable: true, State: dice.StateDisconnected},
		Adapter:          &dice.PlatformAdapterHTTP{},
	}})

	_, resp := callGroupQuit(t, token)
	if resp["result"] != false || resp["err"] == "" {
		t.Fatalf("response = %v, want result:false with err", resp)
	}
}

func TestGroupQuitRejectsUnsupportedAdapter(t *testing.T) {
	token := newGroupQuitTestDice(t, []*dice.EndPointInfo{{
		EndPointInfoBase: dice.EndPointInfoBase{UserID: "QQ:1", Enable: true, State: dice.StateConnected},
		Adapter:          &dice.PlatformAdapterHTTP{},
	}})

	_, resp := callGroupQuit(t, token)
	if resp["result"] != false || resp["err"] == "" {
		t.Fatalf("response = %v, want result:false with err", resp)
	}
}
