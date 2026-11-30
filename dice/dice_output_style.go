package dice

import (
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	outputStyleHiddenPlaceholder = "[已隐藏]"
	outputStyleAuditLimit        = 100
	outputStyleAuditPreviewLimit = 300
	outputStyleSuffixLimit       = 50
	outputStyleExtraHiddenMin    = 3
	outputStyleExtraHiddenMax    = 200
	outputStyleExtraHiddenLimit  = 50
)

// OutputStyleConfig 控制骰子发出文本的统一处理。
// 该配置只做局部改写与脱敏，不参与敏感词拦截、记分或处罚。
type OutputStyleConfig struct {
	Enable        bool     `json:"enable" yaml:"enable"`
	StripEmoji    bool     `json:"stripEmoji" yaml:"stripEmoji"`
	ReplySuffix   string   `json:"replySuffix" yaml:"replySuffix"`
	RedactSecrets bool     `json:"redactSecrets" yaml:"redactSecrets"`
	ExtraHidden   []string `json:"extraHidden" yaml:"extraHidden"`
	DebugAudit    bool     `json:"debugAudit" yaml:"debugAudit"`
}

// OutputStyleAuditEntry 是调试审计中的一条改写记录，仅保存在内存。
type OutputStyleAuditEntry struct {
	Time      int64    `json:"time"`
	Target    string   `json:"target"`
	Group     bool     `json:"group"`
	Hits      []string `json:"hits"`
	BeforeLen int      `json:"beforeLen"`
	AfterLen  int      `json:"afterLen"`
	Preview   string   `json:"preview"`
}

type outputStyleAuditBuffer struct {
	mu      sync.Mutex
	entries []OutputStyleAuditEntry
}

var (
	// 常见键值形式的凭据：只匹配“键 + 分隔符”，值由 redactKeyValueSecrets
	// 单独解析，支持引号内空格和常见云厂商密钥字段。
	outputStyleSecretKVRe = regexp.MustCompile(`(?i)\b((?:aws[_-]?)?(?:secret[_-]?access[_-]?key|access[_-]?key(?:[_-]?id)?|client[_-]?secret|private[_-]?key|sign[_-]?key|secret[_-]?key|secret|access[_-]?token|refresh[_-]?token|api[_-]?key|token|password|passwd|pwd|authorization))(\s*[:=：]\s*)`)
	// 中文标签形式的凭据。
	outputStyleSecretCNRe = regexp.MustCompile(`((?:密钥|私钥|凭据|密码|口令|令牌|解锁码))(\s*[:：=]\s*)`)
	// 常见密钥前缀，值本身即可识别。
	outputStyleSecretKeyRe = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}`)
	// Bearer 令牌。
	outputStyleBearerRe = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{12,}`)
	// emoji 与组合序列；不删除 ★、☆ 等普通装饰符号。
	outputStyleEmojiRe = regexp.MustCompile(`[\x{1F000}-\x{1FAFF}\x{1F1E6}-\x{1F1FF}]|[\x{2600}-\x{27BF}]\x{FE0F}|[0-9#*]\x{FE0F}\x{20E3}|\x{FE0F}|\x{200D}|\x{20E3}`)
	// 审计预览额外遮蔽长串，降低未知格式凭据被写入内存记录的风险。
	outputStyleAuditTokenRe = regexp.MustCompile(`[A-Za-z0-9_\-]{24,}`)
)

// GetOutputStyleConfig 返回当前配置的副本，避免调用方修改内部切片。
func (d *Dice) GetOutputStyleConfig() OutputStyleConfig {
	d.outputStyleMu.RLock()
	defer d.outputStyleMu.RUnlock()
	cfg := d.Config.OutputStyle
	cfg.ExtraHidden = append([]string{}, cfg.ExtraHidden...)
	return cfg
}

// SetOutputStyleConfig 写入配置。调用方负责校验长度和数量。
func (d *Dice) SetOutputStyleConfig(cfg OutputStyleConfig) {
	cfg.ReplySuffix = strings.TrimSpace(cfg.ReplySuffix)
	cfg.ExtraHidden = normalizeOutputStyleHidden(cfg.ExtraHidden)
	d.outputStyleMu.Lock()
	d.Config.OutputStyle = cfg
	d.outputStyleMu.Unlock()
}

func normalizeOutputStyleHidden(items []string) []string {
	result := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || item == outputStyleHiddenPlaceholder {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		result = append(result, item)
	}
	return result
}

// PreviewOutputStyle 使用当前配置预览改写结果，不检查总开关，便于配置时查看效果。
func (d *Dice) PreviewOutputStyle(text string) (string, []string) {
	return PreviewOutputStyleWithConfig(d.GetOutputStyleConfig(), text)
}

// PreviewOutputStyleWithConfig 使用调用方提供的配置预览，供 WebUI 在未保存时测试。
func PreviewOutputStyleWithConfig(cfg OutputStyleConfig, text string) (string, []string) {
	cfg.Enable = true
	return applyOutputStyleConfig(cfg, text)
}

func (d *Dice) applyOutputStyle(targetID string, group bool, text string) (string, bool) {
	text, hits, beforeLen := d.applyOutputStyleRewrite(text)
	text = d.applyOutputStyleSuffix(targetID, group, beforeLen, text, hits)
	return text, true
}

// applyOutputStyleRewrite 在敏感词审查前执行脱敏和表情清理。
func (d *Dice) applyOutputStyleRewrite(text string) (string, []string, int) {
	cfg := d.GetOutputStyleConfig()
	if !cfg.Enable {
		return text, nil, 0
	}
	beforeLen := utf8.RuneCountInString(text)
	hits := make([]string, 0, 2)
	if cfg.RedactSecrets {
		next := redactOutputSecrets(text, cfg.ExtraHidden)
		if next != text {
			hits = append(hits, "redact")
		}
		text = next
	}
	if cfg.StripEmoji {
		next := outputStyleEmojiRe.ReplaceAllString(text, "")
		if next != text {
			hits = append(hits, "emoji")
		}
		text = next
	}
	return text, hits, beforeLen
}

// applyOutputStyleSuffix 在敏感词审查后追加统一后缀，确保拒绝提示也符合统一风格。
func (d *Dice) applyOutputStyleSuffix(targetID string, group bool, beforeLen int, text string, hits []string) string {
	cfg := d.GetOutputStyleConfig()
	if !cfg.Enable {
		return text
	}
	if suffix := strings.TrimSpace(cfg.ReplySuffix); suffix != "" && text != "" && !strings.HasSuffix(text, suffix) {
		text += suffix
		hits = append(hits, "suffix")
	}
	if len(hits) > 0 {
		d.recordOutputStyleAudit(cfg, targetID, group, hits, beforeLen, text)
	}
	return text
}

func applyOutputStyleConfig(cfg OutputStyleConfig, text string) (string, []string) {
	hits := make([]string, 0, 3)
	if cfg.RedactSecrets {
		next := redactOutputSecrets(text, cfg.ExtraHidden)
		if next != text {
			hits = append(hits, "redact")
		}
		text = next
	}
	if cfg.StripEmoji {
		next := outputStyleEmojiRe.ReplaceAllString(text, "")
		if next != text {
			hits = append(hits, "emoji")
		}
		text = next
	}
	if suffix := strings.TrimSpace(cfg.ReplySuffix); suffix != "" && text != "" && !strings.HasSuffix(text, suffix) {
		text += suffix
		hits = append(hits, "suffix")
	}
	return text, hits
}

func redactOutputSecrets(text string, extraHidden []string) string {
	text = redactKeyValueSecrets(text, outputStyleSecretKVRe)
	text = redactKeyValueSecrets(text, outputStyleSecretCNRe)
	text = outputStyleSecretKeyRe.ReplaceAllString(text, "sk-"+outputStyleHiddenPlaceholder)
	text = outputStyleBearerRe.ReplaceAllString(text, "Bearer "+outputStyleHiddenPlaceholder)
	for _, item := range extraHidden {
		if item == "" || item == outputStyleHiddenPlaceholder {
			continue
		}
		text = strings.ReplaceAll(text, item, outputStyleHiddenPlaceholder)
	}
	return text
}

// redactKeyValueSecrets 在“键 + 分隔符”之后解析值：
// - 引号包裹的值允许包含空格，保留引号只替换内容；
// - 裸值在空白或常见分隔符处结束；
// - 少于 3 个字符或已经是占位符时不处理，避免误伤短文本。
func redactKeyValueSecrets(text string, re *regexp.Regexp) string {
	matches := re.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		start, matchEnd := m[0], m[1]
		if start < last || matchEnd > len(text) {
			continue
		}
		valueStart := matchEnd
		valueEnd := valueStart
		if valueStart < len(text) {
			switch text[valueStart] {
			case '"', '\'':
				quote := text[valueStart]
				i := valueStart + 1
				for i < len(text) {
					if text[i] == quote {
						i++
						break
					}
					i++
				}
				valueEnd = i
			default:
				i := valueStart
				for i < len(text) {
					r, size := utf8.DecodeRuneInString(text[i:])
					if isSecretValueDelimiter(r) {
						break
					}
					i += size
				}
				valueEnd = i
			}
		}
		if valueEnd <= valueStart {
			continue
		}
		value := text[valueStart:valueEnd]
		raw := value
		if len(raw) >= 2 && (raw[0] == '"' || raw[0] == '\'') && raw[len(raw)-1] == raw[0] {
			raw = raw[1 : len(raw)-1]
		}
		if utf8.RuneCountInString(raw) < 3 || raw == outputStyleHiddenPlaceholder {
			continue
		}
		b.WriteString(text[last:start])
		b.WriteString(text[start:valueStart])
		if value[0] == '"' || value[0] == '\'' {
			b.WriteByte(value[0])
			b.WriteString(outputStyleHiddenPlaceholder)
			b.WriteByte(value[0])
		} else {
			b.WriteString(outputStyleHiddenPlaceholder)
		}
		last = valueEnd
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

func isSecretValueDelimiter(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', ',', ';', ')', ']', '}', '>', '，', '。', '；', '[', '{':
		return true
	default:
		return false
	}
}

func (d *Dice) recordOutputStyleAudit(cfg OutputStyleConfig, targetID string, group bool, hits []string, beforeLen int, text string) {
	if !cfg.DebugAudit {
		return
	}
	entry := OutputStyleAuditEntry{
		Time:      time.Now().Unix(),
		Target:    targetID,
		Group:     group,
		Hits:      append([]string(nil), hits...),
		BeforeLen: beforeLen,
		AfterLen:  utf8.RuneCountInString(text),
		Preview:   maskOutputStyleAuditText(text, cfg.ExtraHidden),
	}
	d.outputStyleAudit.mu.Lock()
	d.outputStyleAudit.entries = append(d.outputStyleAudit.entries, entry)
	if len(d.outputStyleAudit.entries) > outputStyleAuditLimit {
		d.outputStyleAudit.entries = d.outputStyleAudit.entries[len(d.outputStyleAudit.entries)-outputStyleAuditLimit:]
	}
	d.outputStyleAudit.mu.Unlock()
	if d.Logger != nil {
		d.Logger.Infof("发言风格: 目标=%s 命中=%s 长度=%d->%d", targetID, strings.Join(hits, ","), beforeLen, entry.AfterLen)
	}
}

// GetOutputStyleAudit 返回审计记录副本，按时间倒序排列。
func (d *Dice) GetOutputStyleAudit() []OutputStyleAuditEntry {
	d.outputStyleAudit.mu.Lock()
	defer d.outputStyleAudit.mu.Unlock()
	entries := make([]OutputStyleAuditEntry, 0, len(d.outputStyleAudit.entries))
	entries = append(entries, d.outputStyleAudit.entries...)
	slices.Reverse(entries)
	return entries
}

// ClearOutputStyleAudit 清空内存中的审计记录。
func (d *Dice) ClearOutputStyleAudit() {
	d.outputStyleAudit.mu.Lock()
	d.outputStyleAudit.entries = nil
	d.outputStyleAudit.mu.Unlock()
}

func maskOutputStyleAuditText(text string, extraHidden []string) string {
	text = redactOutputSecrets(text, extraHidden)
	text = outputStyleAuditTokenRe.ReplaceAllString(text, outputStyleHiddenPlaceholder)
	return truncateOutputStyleRunes(text, outputStyleAuditPreviewLimit)
}

func truncateOutputStyleRunes(text string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit]) + "…"
}
