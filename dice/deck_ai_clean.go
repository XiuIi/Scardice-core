package dice

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DeckAICleanStats 记录 AI 输出清洗结果，只写任务日志，不在界面展示。
type DeckAICleanStats struct {
	Items         int
	Changed       int
	Removed       int
	GroupsRemoved int
}

var (
	deckAITableSeparatorRe = regexp.MustCompile(`^[ \t]*\|?[ \t]*:?-{3,}:?[ \t]*(\|[ \t]*:?-{3,}:?[ \t]*)+\|?[ \t]*$`)
	deckAIHorizontalRuleRe = regexp.MustCompile(`^[ \t]*([-*_][ \t]*){3,}$`)
	deckAIBoldMarkerRe     = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	deckAIUnderscoreBoldRe = regexp.MustCompile(`__([^_\n]+)__`)
	deckAIInlineCodeRe     = regexp.MustCompile("`([^`\\n]+)`")
)

// cleanDeckAIOutput 清洗 AI 返回的条目文本：
// 去掉 Markdown 标题、表格竖线、分隔线、引用、项目符号和成对标记，
// 保留 1. 2. 这类编号；空白条目和空组会被删除。
// 该函数只作用于 AI 输出，不用于用户上传的牌堆。
func cleanDeckAIOutput(deck map[string]any) (map[string]any, DeckAICleanStats) {
	stats := DeckAICleanStats{}
	if deck == nil {
		return nil, stats
	}
	out := make(map[string]any, len(deck))
	removedGroups := map[string]bool{}

	for name, value := range deck {
		if name == "_keys" || deckAIDeckMetaKeys[name] || deckAIDeckRemovedKeys[name] || strings.HasPrefix(name, "_") {
			out[name] = value
			continue
		}
		switch list := value.(type) {
		case []string:
			cleaned := make([]string, 0, len(list))
			for _, item := range list {
				stats.Items++
				text, changed, removed := cleanDeckAIItem(item)
				if removed {
					stats.Removed++
					continue
				}
				if changed {
					stats.Changed++
				}
				cleaned = append(cleaned, text)
			}
			if len(cleaned) == 0 && len(list) > 0 {
				stats.GroupsRemoved++
				removedGroups[name] = true
				continue
			}
			out[name] = cleaned
		case []any:
			cleaned := make([]any, 0, len(list))
			onlyStrings := true
			for _, raw := range list {
				item, ok := raw.(string)
				if !ok {
					onlyStrings = false
					cleaned = append(cleaned, raw)
					continue
				}
				stats.Items++
				text, changed, removed := cleanDeckAIItem(item)
				if removed {
					stats.Removed++
					continue
				}
				if changed {
					stats.Changed++
				}
				cleaned = append(cleaned, text)
			}
			if onlyStrings && len(cleaned) == 0 && len(list) > 0 {
				stats.GroupsRemoved++
				removedGroups[name] = true
				continue
			}
			out[name] = cleaned
		default:
			// 非列表交由后续校验报错，不在清洗层改变类型。
			out[name] = value
		}
	}

	if len(removedGroups) > 0 {
		if keys, ok := out["_keys"]; ok {
			out["_keys"] = filterDeckAIKeys(keys, removedGroups)
		}
	}
	return out, stats
}

func filterDeckAIKeys(value any, removed map[string]bool) any {
	switch keys := value.(type) {
	case []string:
		out := make([]string, 0, len(keys))
		for _, key := range keys {
			if !removed[key] {
				out = append(out, key)
			}
		}
		return out
	case []any:
		out := make([]any, 0, len(keys))
		for _, key := range keys {
			if text, ok := key.(string); ok && removed[text] {
				continue
			}
			out = append(out, key)
		}
		return out
	default:
		return value
	}
}

func cleanDeckAIItem(item string) (string, bool, bool) {
	original := item
	text := strings.Map(func(r rune) rune {
		switch r {
		case '\uFEFF', '\u200B', '\u200C', '\u200D', '\u2060':
			return -1
		}
		return r
	}, item)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	lines := strings.Split(text, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if deckAIHorizontalRuleRe.MatchString(line) || deckAITableSeparatorRe.MatchString(line) {
			continue
		}
		if row, ok := cleanDeckAITableRow(line); ok {
			if row != "" {
				cleaned = append(cleaned, row)
			}
			continue
		}
		line = cleanDeckAILinePrefixes(line)
		line = cleanDeckAIInlineMarkers(line)
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		cleaned = append(cleaned, line)
	}
	result := strings.TrimSpace(strings.Join(cleaned, "\n"))
	if result == "" {
		return "", true, true
	}
	return result, result != original, false
}

func cleanDeckAITableRow(line string) (string, bool) {
	if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") || strings.Count(line, "|") < 2 {
		return "", false
	}
	parts := strings.Split(line, "|")
	if len(parts) >= 2 {
		parts = parts[1 : len(parts)-1]
	}
	cells := make([]string, 0, len(parts))
	for _, part := range parts {
		cell := strings.TrimSpace(part)
		if cell != "" {
			cells = append(cells, cell)
		}
	}
	if len(cells) == 0 {
		return "", true
	}
	return strings.Join(cells, "，"), true
}

func cleanDeckAILinePrefixes(line string) string {
	for {
		next := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(next, ">") {
			next = strings.TrimLeft(strings.TrimPrefix(next, ">"), " \t")
			line = next
			continue
		}
		if heading := trimDeckAIHeading(next); heading != next {
			line = heading
			continue
		}
		if bullet := trimDeckAIBullet(next); bullet != next {
			line = bullet
			continue
		}
		return line
	}
}

func trimDeckAIHeading(line string) string {
	count := 0
	for count < len(line) && line[count] == '#' && count < 6 {
		count++
	}
	if count == 0 {
		return line
	}
	after := line[count:]
	hadSpace := len(after) > 0 && (after[0] == ' ' || after[0] == '\t')
	rest := strings.TrimLeft(after, " \t")
	if rest == "" {
		return ""
	}
	r, _ := utf8.DecodeRuneInString(rest)
	// 没有空格的 #1、#FF0000、#include 视为有意义前缀，保留。
	if !hadSpace && r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
		return line
	}
	return rest
}

func trimDeckAIBullet(line string) string {
	if line == "" {
		return line
	}
	r, size := utf8.DecodeRuneInString(line)
	switch r {
	case '•':
		return strings.TrimLeft(line[size:], " \t")
	case '-', '*', '+':
		rest := line[size:]
		if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
			return line
		}
		return strings.TrimLeft(rest, " \t")
	default:
		return line
	}
}

func cleanDeckAIInlineMarkers(line string) string {
	line = deckAIBoldMarkerRe.ReplaceAllString(line, "$1")
	line = deckAIUnderscoreBoldRe.ReplaceAllString(line, "$1")
	line = deckAIInlineCodeRe.ReplaceAllString(line, "$1")
	line = strings.ReplaceAll(line, "`", "")
	if len(line) >= 2 {
		first, last := line[0], line[len(line)-1]
		if (first == '*' && last == '*') || (first == '_' && last == '_') {
			if inner := strings.TrimSpace(line[1 : len(line)-1]); inner != "" {
				line = inner
			}
		}
	}
	return line
}
