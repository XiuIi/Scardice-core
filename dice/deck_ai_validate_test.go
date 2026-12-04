package dice

import (
	"strings"
	"testing"
)

func TestValidateDeckAIDeckDropsEmptyKeys(t *testing.T) {
	result, err := ValidateDeckAIDeck(map[string]any{
		"roll":  []any{"1d100"},
		"_keys": []any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(result.JSON), `"_keys"`) {
		t.Fatalf("empty _keys should be dropped: %s", result.JSON)
	}
	info := newDeckAIDeckInfo()
	if err := tryParseDiceE(result.JSON, info, false); err != nil {
		t.Fatal(err)
	}
	if !info.Command["roll"] {
		t.Fatal("group should stay visible when _keys is empty")
	}
}

func TestValidateDeckAIDeckOK(t *testing.T) {
	deck := map[string]any{
		"roll":     []any{"1", "2"},
		"_keys":    []any{"roll"},
		"_title":   []any{"测试"},
		"_storeID": []any{"store"},
		"$schema":  "v1",
		"_export":  []any{"roll"},
	}
	result, err := ValidateDeckAIDeck(deck)
	if err != nil {
		t.Fatal(err)
	}
	if result.Groups != 1 || result.Items != 2 {
		t.Fatalf("groups/items = %d/%d, want 1/2", result.Groups, result.Items)
	}
	text := string(result.JSON)
	if strings.Contains(text, "_storeID") || strings.Contains(text, "$schema") || strings.Contains(text, "_export") {
		t.Fatalf("removed keys leaked into output: %s", text)
	}
	if !strings.Contains(text, "_keys") || !strings.Contains(text, "_title") {
		t.Fatalf("_keys/_title should be preserved: %s", text)
	}
}

func TestValidateDeckAINonStringItemRejected(t *testing.T) {
	deck := map[string]any{"roll": []any{"1", 2}}
	if _, err := ValidateDeckAIDeck(deck); err == nil {
		t.Fatal("non-string item must be rejected")
	}
}

func TestValidateDeckAIKeysRules(t *testing.T) {
	cases := []map[string]any{
		{"roll": []any{"1"}, "_keys": []any{"missing"}},
		{"roll": []any{"1"}, "_keys": []any{"_title"}},
		{"roll": []any{"1"}, "_keys": []any{""}},
	}
	for _, deck := range cases {
		if _, err := ValidateDeckAIDeck(deck); err == nil {
			t.Fatalf("invalid _keys should be rejected: %+v", deck)
		}
	}

	result, err := ValidateDeckAIDeck(map[string]any{
		"roll":  []any{"1"},
		"_keys": []any{"roll", "roll"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result.JSON), `"roll"`) {
		t.Fatal("valid _keys lost")
	}
}

func TestValidateDeckAIReservedGroupNameRejected(t *testing.T) {
	for _, name := range []string{"__proto__", "constructor", "prototype"} {
		deck := map[string]any{name: []any{"1"}}
		if _, err := ValidateDeckAIDeck(deck); err == nil {
			t.Fatalf("reserved group %q must be rejected", name)
		}
	}
}

func TestValidateDeckAIUnknownMetadataKeyRejected(t *testing.T) {
	deck := map[string]any{"_foo": []any{"1"}, "roll": []any{"1"}}
	if _, err := ValidateDeckAIDeck(deck); err == nil {
		t.Fatal("unknown _ key must be rejected")
	}
}

func TestValidateDeckAIOnlyMetadataRejected(t *testing.T) {
	deck := map[string]any{"_title": []any{"只有标题"}}
	if _, err := ValidateDeckAIDeck(deck); err == nil {
		t.Fatal("deck with only metadata must be rejected")
	}
}

func TestValidateDeckAIEmptyGroupWarns(t *testing.T) {
	result, err := ValidateDeckAIDeck(map[string]any{
		"roll":  []any{"1"},
		"empty": []any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, warning := range result.Warnings {
		if strings.Contains(warning, "empty") {
			found = true
		}
	}
	if !found {
		t.Fatalf("empty group warning missing: %v", result.Warnings)
	}
}

func TestValidateDeckAIItemTooLongRejected(t *testing.T) {
	deck := map[string]any{"roll": []any{strings.Repeat("x", deckAIMaxItemRunes+1)}}
	if _, err := ValidateDeckAIDeck(deck); err == nil {
		t.Fatal("oversized item must be rejected")
	}
}

func TestValidateDeckAIValueNotArrayRejected(t *testing.T) {
	deck := map[string]any{"roll": "not-an-array"}
	if _, err := ValidateDeckAIDeck(deck); err == nil {
		t.Fatal("non-array group value must be rejected")
	}
}
