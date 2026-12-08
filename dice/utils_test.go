package dice_test

import (
	"strings"
	"testing"
	"time"

	"Scardice-core/dice"
)

func TestGenerateUITokenStillValid(t *testing.T) {
	token, err := dice.GenerateUIToken(time.Hour)
	if err != nil {
		t.Fatalf("GenerateUIToken() error = %v", err)
	}
	if !dice.UITokenValid(token) {
		t.Fatalf("fresh token %q should be valid", token)
	}
	if dice.UITokenValid("plain-token") {
		t.Fatal("token without expiry should be invalid")
	}
	if dice.UITokenValid("random:0") {
		t.Fatal("token with non-future expiry should be invalid")
	}
}

func TestNormalizeUIPasswordIterations(t *testing.T) {
	if got := dice.NormalizeUIPasswordIterations(0); got != 1000 {
		t.Fatalf("zero iterations normalized to %d, want 1000", got)
	}
	if got := dice.NormalizeUIPasswordIterations(210000); got != 210000 {
		t.Fatalf("210000 iterations normalized to %d", got)
	}
	if got := dice.NormalizeUIPasswordIterations(1 << 30); got != 1000000 {
		t.Fatalf("oversized iterations normalized to %d, want 1000000", got)
	}
}

func TestLimitCommandReasonText(t *testing.T) {
	short := "普通原因"
	if got := dice.LimitCommandReasonText(short); got != short {
		t.Fatalf("expected short text to remain unchanged, got %q", got)
	}

	suffixLen := len([]rune(dice.CommandReasonOmitSuffix))
	assertTruncate := func(t *testing.T, input string, expectedPrefix string) {
		t.Helper()
		got := dice.LimitCommandReasonText(input)
		if !strings.HasSuffix(got, dice.CommandReasonOmitSuffix) {
			t.Fatalf("expected truncated text to include suffix, got %q", got)
		}
		gotRunes := []rune(got)
		expectedLen := dice.CommandReasonMaxLen + suffixLen
		if len(gotRunes) != expectedLen {
			t.Fatalf("expected truncated text length %d, got %d", expectedLen, len(gotRunes))
		}
		if string(gotRunes[:dice.CommandReasonMaxLen]) != expectedPrefix {
			t.Fatalf("expected truncated text to keep prefix, got %q", got)
		}
	}

	assertTruncate(t, strings.Repeat("测", dice.CommandReasonMaxLen+1), strings.Repeat("测", dice.CommandReasonMaxLen))
	assertTruncate(t, strings.Repeat("a", dice.CommandReasonMaxLen+1), strings.Repeat("a", dice.CommandReasonMaxLen))
}
