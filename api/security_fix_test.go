package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"

	"Scardice-core/dice"
)

func TestDiceExecSplitOptions(t *testing.T) {
	manager := &dice.DiceManager{}
	manager.AccessTokens.Store("test-token", true)
	oldDice, oldDM := myDice, dm
	myDice = &dice.Dice{Parent: manager}
	dm = manager
	t.Cleanup(func() { myDice, dm = oldDice, oldDM })

	req := httptest.NewRequest(http.MethodGet, "/sd-api/dice/exec/split_options", nil)
	req.Header.Set("token", "test-token")
	rec := httptest.NewRecorder()
	e := echo.New()
	if err := DiceExecSplitOptions(e.NewContext(req, rec)); err != nil {
		t.Fatalf("DiceExecSplitOptions() error = %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var got struct {
		DefaultKey string `json:"defaultKey"`
		Options    []struct {
			Key             string `json:"key"`
			MessageSplitLen int    `json:"messageSplitLen"`
		} `json:"options"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.DefaultKey != "qq" || len(got.Options) != 3 {
		t.Fatalf("unexpected split options: %+v", got)
	}
}

func TestDoAuthSetsHeaderOnExpiredToken(t *testing.T) {
	manager := &dice.DiceManager{}
	manager.AccessTokens.Store("expired:1", true)
	oldDice := myDice
	myDice = &dice.Dice{Parent: manager}
	t.Cleanup(func() { myDice = oldDice })

	req := httptest.NewRequest(http.MethodGet, "/sd-api/baseInfo", nil)
	req.Header.Set("token", "expired:1")
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	if doAuth(c) {
		t.Fatal("doAuth() should reject expired token")
	}
	if rec.Header().Get(authErrorHeader) != "1" {
		t.Fatalf("%s header = %q, want 1", authErrorHeader, rec.Header().Get(authErrorHeader))
	}
	if manager.AccessTokens.Exists("expired:1") {
		t.Fatal("expired token should be removed")
	}
}

func TestDoAuthAcceptsPlainStoredToken(t *testing.T) {
	manager := &dice.DiceManager{}
	manager.AccessTokens.Store("plain-test-token", true)
	oldDice := myDice
	myDice = &dice.Dice{Parent: manager}
	t.Cleanup(func() { myDice = oldDice })

	req := httptest.NewRequest(http.MethodGet, "/sd-api/baseInfo", nil)
	req.Header.Set("token", "plain-test-token")
	rec := httptest.NewRecorder()
	if !doAuth(echo.New().NewContext(req, rec)) {
		t.Fatal("doAuth() should accept stored plain test token")
	}
}
