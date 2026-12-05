package dice

import (
	"strings"
	"testing"
)

func TestCleanDeckAIItemMarkdown(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"heading", "# 标题", "标题"},
		{"heading no space", "#标题", "标题"},
		{"heading level", "### 小节", "小节"},
		{"blockquote", "> 引用", "引用"},
		{"bullet dash", "- 条目", "条目"},
		{"bullet star", "* 条目", "条目"},
		{"bullet plus", "+ 条目", "条目"},
		{"bullet dot", "• 条目", "条目"},
		{"table row", "| 名称 | 效果 |", "名称，效果"},
		{"table separator", "|---|---|", ""},
		{"horizontal rule", "---", ""},
		{"bold", "**粗体**", "粗体"},
		{"italic", "*斜体*", "斜体"},
		{"underscore italic", "_斜体_", "斜体"},
		{"code", "`代码`", "代码"},
		{"numbered keeps", "1. 条目", "1. 条目"},
		{"hash one keeps", "#1 攻击", "#1 攻击"},
		{"color keeps", "#FF0000", "#FF0000"},
		{"csharp keeps", "C#", "C#"},
		{"negative keeps", "-5 伤害", "-5 伤害"},
		{"inline pipe keeps", "a | b", "a | b"},
		{"blank lines", "# 标题\n\n正文", "标题\n正文"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, removed := cleanDeckAIItem(tc.in)
			if removed {
				if tc.want != "" {
					t.Fatalf("cleanDeckAIItem(%q) removed, want %q", tc.in, tc.want)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("cleanDeckAIItem(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCleanDeckAIOutputDropsEmptyGroupAndKeys(t *testing.T) {
	deck := map[string]any{
		"武器":    []any{"# 长剑", "| 伤害 | 1d8 |"},
		"空组":    []any{"---"},
		"_keys": []any{"武器", "空组"},
	}
	cleaned, stats := cleanDeckAIOutput(deck)
	if stats.GroupsRemoved != 1 {
		t.Fatalf("GroupsRemoved = %d, want 1", stats.GroupsRemoved)
	}
	if _, ok := cleaned["空组"]; ok {
		t.Fatal("empty group should be removed")
	}
	keys, ok := cleaned["_keys"].([]any)
	if !ok {
		t.Fatalf("_keys type = %T", cleaned["_keys"])
	}
	if len(keys) != 1 || keys[0] != "武器" {
		t.Fatalf("_keys = %#v, want [武器]", keys)
	}
}

func TestValidateDeckAIDeckCleansItems(t *testing.T) {
	result, err := ValidateDeckAIDeck(map[string]any{
		"武器":    []any{"# 长剑", "| 伤害 | 1d8 |", "1. 挥砍", "C#"},
		"_keys": []any{"武器"},
	})
	if err != nil {
		t.Fatal(err)
	}
	text := string(result.JSON)
	for _, want := range []string{"长剑", "伤害，1d8", "1. 挥砍", "C#"} {
		if !strings.Contains(text, want) {
			t.Fatalf("result missing %q: %s", want, text)
		}
	}
	for _, unwanted := range []string{"# 长剑", "| 伤害 |", "---"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("result still contains %q: %s", unwanted, text)
		}
	}
	if result.CleanStats.Changed == 0 {
		t.Fatal("CleanStats.Changed should be > 0")
	}
}
