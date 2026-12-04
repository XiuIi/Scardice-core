package dice

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const deckAIPrecheckErrLimit = 1024

// newDeckAIDeckInfo parser 自身不初始化这三个 map，漏了会 nil map panic。
func newDeckAIDeckInfo() *DeckInfo {
	return &DeckInfo{
		DeckItems:          map[string][]string{},
		Command:            map[string]bool{},
		CloudDeckItemInfos: map[string]*CloudDeckItemInfo{},
	}
}

func tryDeckAIDeckInfo(text []byte, format string) (*DeckInfo, error) {
	info := newDeckAIDeckInfo()
	var err error
	switch format {
	case "Dice!":
		err = tryParseDiceE(text, info, false)
	case "Seal":
		err = tryParseSeal(text, info)
	case "SinaNya":
		err = tryParseSinaNya(text, info)
	default:
		return nil, errors.New("未知牌堆格式")
	}
	if err != nil {
		return nil, err
	}
	return info, nil
}

func runDeckAIPrecheck(jobTmpDir string, candidate *DeckAICandidate) (*DeckAIPrecheck, []byte, error) {
	data, err := os.ReadFile(filepath.Join(jobTmpDir, filepath.FromSlash(candidate.Path)))
	if err != nil {
		return nil, nil, errors.New("读取候选文件失败: " + err.Error())
	}
	text, encoding, converted, err := decodeDeckAIText(data)
	if err != nil {
		return nil, nil, errors.New("候选文件不是可识别的文本")
	}

	report := &DeckAIPrecheck{
		SelectedCandidate: candidate.Index,
		Encoding:          encoding,
		Converted:         converted,
		Attempts:          []*DeckAIPrecheckAttempt{},
	}
	var selectedInfo *DeckInfo
	var selectedFormat string
	for _, format := range deckAIParserOrder(candidate, text) {
		attempt := &DeckAIPrecheckAttempt{Format: format}
		info, err := tryDeckAIDeckInfo(text, format)
		if err != nil {
			attempt.Err = deckAITruncate(err.Error(), deckAIPrecheckErrLimit)
		} else {
			groups, items := deckAICountItems(info, format)
			attempt.Groups = groups
			attempt.Items = items
			attempt.OK = groups > 0 && items > 0
			if !attempt.OK {
				attempt.Err = "没有找到有效牌组条目"
			} else if selectedInfo == nil {
				selectedInfo = info
				selectedFormat = format
			}
		}
		report.Attempts = append(report.Attempts, attempt)
	}
	if selectedInfo == nil {
		report.Ready = false
		return report, text, nil
	}
	report.Ready = true
	report.SelectedFormat = selectedFormat
	report.Groups, report.Items = deckAICountItems(selectedInfo, selectedFormat)
	report.ResultName, report.ResultExt = deckAIResultName(candidate.Name, selectedFormat)
	report.Warnings = append(report.Warnings, deckAIPrecheckWarnings(selectedInfo, selectedFormat)...)
	report.Warnings = append(report.Warnings, deckAIResourceWarnings(selectedInfo, selectedFormat, jobTmpDir, candidate)...)
	return report, text, nil
}

func deckAIParserOrder(candidate *DeckAICandidate, text []byte) []string {
	switch strings.ToLower(path.Ext(candidate.Name)) {
	case ".json", ".jsonc", ".hjson":
		return []string{"Dice!", "Seal", "SinaNya"}
	case ".yaml", ".yml":
		// YAML 必须先走 SinaNya；先试 Dice 会被 HJSON 兜底吃掉内联数组。
		return []string{"SinaNya", "Seal", "Dice!"}
	case ".toml":
		return []string{"Seal", "Dice!", "SinaNya"}
	}
	return deckAIContentHintOrder(text)
}

func deckAIContentHintOrder(text []byte) []string {
	s := string(text)
	hasDice := strings.Contains(s, "_title") || strings.Contains(s, "_keys") || strings.Contains(s, "$schema")
	hasSeal := strings.Contains(s, "[meta]") || strings.Contains(s, "[decks")
	hasSinaNya := strings.Contains(s, "name:") && strings.Contains(s, "command:") && strings.Contains(s, "default:")
	switch {
	case hasDice:
		return []string{"Dice!", "Seal", "SinaNya"}
	case hasSeal:
		return []string{"Seal", "Dice!", "SinaNya"}
	case hasSinaNya:
		return []string{"SinaNya", "Seal", "Dice!"}
	default:
		return []string{"Dice!", "Seal", "SinaNya"}
	}
}

var deckAISinaNyaMetaKeys = map[string]bool{
	"name": true, "author": true, "version": true, "command": true,
	"license": true, "desc": true, "info": true, "update_urls": true,
	"store_id": true, "etag": true,
}

// deckAICountItems 按格式排除元数据键，只统计非空条目。
// Dice! 的 DeckItems 包含 _title/_author/_keys；SinaNya 包含 info/update_urls；
// Seal 的 _ / __ 组是真实组，不能按 _ 排除。
func deckAICountItems(info *DeckInfo, format string) (groups, items int) {
	if info == nil {
		return 0, 0
	}
	for name, list := range info.DeckItems {
		if format == "Dice!" && strings.HasPrefix(name, "_") {
			continue
		}
		if format == "SinaNya" && deckAISinaNyaMetaKeys[name] {
			continue
		}
		count := 0
		for _, item := range list {
			if strings.TrimSpace(item) != "" {
				count++
			}
		}
		if count > 0 {
			groups++
			items += count
		}
	}
	return groups, items
}

var deckAIItemRefPattern = regexp.MustCompile(`\{([^{}\r\n]{1,64})\}`)

// 只检查常见的资源目录前缀，避免把普通文本误判成文件路径。
var deckAIResourceRefPattern = regexp.MustCompile(`(?:^|[\s"'（(【\[{])((?:\./)?(?:assets|images|img|image|resources)/[^\s"'）)】\]}，。；、]+)`)

// deckAIResourceWarnings 检查 zip 牌堆条目中引用的相对资源是否随包存在。
// 单文件任务没有资源目录，直接跳过。
func deckAIResourceWarnings(info *DeckInfo, format, jobDir string, candidate *DeckAICandidate) []string {
	if info == nil || candidate == nil || !strings.HasPrefix(candidate.Path, "bundle/") {
		return nil
	}
	bundleRoot := filepath.Join(jobDir, "bundle")
	candidateDir := path.Dir(strings.TrimPrefix(candidate.Path, "bundle/"))
	if candidateDir == "." {
		candidateDir = ""
	}
	missing := map[string]bool{}
	scanned := 0
	for name, list := range info.DeckItems {
		if format == "Dice!" && strings.HasPrefix(name, "_") {
			continue
		}
		if format == "SinaNya" && deckAISinaNyaMetaKeys[name] {
			continue
		}
		for _, item := range list {
			if scanned > 20000 {
				break
			}
			scanned++
			for _, match := range deckAIResourceRefPattern.FindAllStringSubmatch(item, -1) {
				ref := strings.TrimPrefix(strings.TrimSpace(match[1]), "./")
				if ref == "" || missing[ref] {
					continue
				}
				if deckAIResourceExists(bundleRoot, candidateDir, ref) {
					continue
				}
				missing[ref] = true
			}
		}
		if scanned > 20000 {
			break
		}
	}
	if len(missing) == 0 {
		return nil
	}
	names := make([]string, 0, len(missing))
	for name := range missing {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > 5 {
		names = names[:5]
	}
	return []string{"以下相对资源在压缩包中不存在: " + strings.Join(names, "、")}
}

func deckAIResourceExists(bundleRoot, candidateDir, ref string) bool {
	rel := filepath.FromSlash(ref)
	paths := []string{
		filepath.Join(bundleRoot, candidateDir, rel),
		filepath.Join(bundleRoot, rel),
	}
	for _, p := range paths {
		if !isDeckAIPathInside(bundleRoot, p) {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func deckAIPrecheckWarnings(info *DeckInfo, format string) []string {
	if info == nil {
		return nil
	}
	var warnings []string
	for name, list := range info.DeckItems {
		if format == "Dice!" && strings.HasPrefix(name, "_") {
			continue
		}
		if format == "SinaNya" && deckAISinaNyaMetaKeys[name] {
			continue
		}
		count := 0
		for _, item := range list {
			if strings.TrimSpace(item) != "" {
				count++
			}
		}
		if count == 0 {
			warnings = append(warnings, fmt.Sprintf("牌组 %s 是空的", name))
		}
	}

	if format == "Dice!" {
		for _, key := range info.DeckItems["_keys"] {
			list, ok := info.DeckItems[key]
			if !ok {
				warnings = append(warnings, fmt.Sprintf("_keys 引用的牌组 %s 不存在", key))
				continue
			}
			empty := true
			for _, item := range list {
				if strings.TrimSpace(item) != "" {
					empty = false
					break
				}
			}
			if empty {
				warnings = append(warnings, fmt.Sprintf("_keys 引用的牌组 %s 是空的", key))
			}
		}
	}

	missing := map[string]bool{}
	scanned := 0
	for name, list := range info.DeckItems {
		if format == "Dice!" && strings.HasPrefix(name, "_") {
			continue
		}
		if format == "SinaNya" && deckAISinaNyaMetaKeys[name] {
			continue
		}
		for _, item := range list {
			if scanned > 20000 {
				break
			}
			scanned++
			for _, match := range deckAIItemRefPattern.FindAllStringSubmatch(item, -1) {
				ref := strings.TrimSpace(match[1])
				if ref == "" || missing[ref] {
					continue
				}
				if _, ok := info.DeckItems[ref]; !ok {
					missing[ref] = true
				}
			}
		}
		if scanned > 20000 {
			break
		}
	}
	if len(missing) > 0 {
		names := make([]string, 0, len(missing))
		for name := range missing {
			names = append(names, name)
		}
		if len(names) > 5 {
			names = names[:5]
		}
		warnings = append(warnings, "以下 {} 引用找不到对应牌组: "+strings.Join(names, "、"))
	}
	return warnings
}

func deckAIResultName(candidateName, format string) (string, string) {
	base := strings.TrimSuffix(path.Base(candidateName), path.Ext(candidateName))
	if base == "" || base == "." || base == "/" {
		base = "deck"
	}
	var ext string
	switch format {
	case "Dice!":
		ext = strings.ToLower(path.Ext(candidateName))
		if ext != ".json" && ext != ".jsonc" && ext != ".hjson" {
			ext = ".json"
		}
	case "Seal":
		ext = ".toml"
	case "SinaNya":
		ext = ".yaml"
	default:
		ext = ".json"
	}
	// info.yaml 会被现有牌堆扫描器跳过，必须改名。
	if ext == ".yaml" && strings.EqualFold(base, "info") {
		base += "-deck"
	}
	return base + ext, ext
}

func deckAITruncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}
