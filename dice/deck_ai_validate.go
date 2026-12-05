package dice

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	deckAIMaxGroups     = 10000
	deckAIMaxItems      = 200000
	deckAIMaxItemRunes  = 100000
	deckAIMaxKeys       = 10000
	deckAIMaxGroupRunes = 200
)

var deckAIDeckMetaKeys = map[string]bool{
	"_title": true, "_author": true, "_version": true, "_license": true,
	"_date": true, "_updateDate": true, "_brief": true,
}

var deckAIDeckRemovedKeys = map[string]bool{
	"_storeID": true, "_updateUrls": true, "_etag": true,
	"$schema": true, "_export": true, "_exports": true,
}

var deckAIReservedGroupNames = map[string]bool{
	"__proto__": true, "constructor": true, "prototype": true,
}

type DeckAIValidatedDeck struct {
	JSON       []byte
	Format     string
	Groups     int
	Items      int
	Warnings   []string
	CleanStats DeckAICleanStats
}

// ValidateDeckAIDeck 严格校验沙箱返回值，再走一遍 Dice! 解析器。
// 非字符串条目直接拒绝，不交给 tryParseDiceE 静默过滤。
// maxBytes 可选，用于覆盖默认 20MB 结果上限。
func ValidateDeckAIDeck(deck map[string]any, maxBytes ...int) (*DeckAIValidatedDeck, error) {
	if deck == nil {
		return nil, errors.New("解析器没有返回牌堆对象")
	}
	deck, cleanStats := cleanDeckAIOutput(deck)
	maxResultBytes := 20 << 20
	if len(maxBytes) > 0 && maxBytes[0] > 0 {
		maxResultBytes = maxBytes[0]
	}
	out := map[string][]string{}
	groupCount := 0
	itemCount := 0

	keys, hasKeys, err := normalizeDeckAIKeys(deck)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(deck))
	for name := range deck {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		value := deck[name]
		if deckAIDeckRemovedKeys[name] {
			continue
		}
		if name == "_keys" {
			continue
		}
		if deckAIDeckMetaKeys[name] {
			list, err := normalizeDeckAIStringList(name, value)
			if err != nil {
				return nil, err
			}
			out[name] = list
			continue
		}
		if strings.HasPrefix(name, "_") {
			return nil, fmt.Errorf("不支持的元数据键: %s", name)
		}
		if strings.TrimSpace(name) == "" {
			return nil, errors.New("组名不能为空")
		}
		if len([]rune(name)) > deckAIMaxGroupRunes {
			return nil, fmt.Errorf("组名过长: %s", deckAITruncate(name, 50))
		}
		if deckAIReservedGroupNames[name] {
			return nil, fmt.Errorf("组名不能使用保留字: %s", name)
		}
		groupCount++
		if groupCount > deckAIMaxGroups {
			return nil, fmt.Errorf("牌组数量超过 %d 个", deckAIMaxGroups)
		}
		list, err := normalizeDeckAIStringList(name, value)
		if err != nil {
			return nil, err
		}
		itemCount += len(list)
		if itemCount > deckAIMaxItems {
			return nil, fmt.Errorf("条目数量超过 %d 条", deckAIMaxItems)
		}
		out[name] = list
	}
	if hasKeys && len(keys) > 0 {
		for _, key := range keys {
			if _, ok := out[key]; !ok {
				return nil, fmt.Errorf("_keys 引用的牌组不存在: %s", key)
			}
		}
		out["_keys"] = keys
	}

	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, errors.New("序列化牌堆失败")
	}
	if len(encoded) > maxResultBytes {
		return nil, fmt.Errorf("结果超过 %dMB", maxResultBytes>>20)
	}
	info := newDeckAIDeckInfo()
	if err := tryParseDiceE(encoded, info, false); err != nil {
		return nil, fmt.Errorf("结果无法被 Dice! 解析: %v", err)
	}
	groups, items := deckAICountItems(info, "Dice!")
	if groups == 0 || items == 0 {
		return nil, errors.New("没有可用的牌组条目")
	}
	warnings := deckAIPrecheckWarnings(info, "Dice!")
	return &DeckAIValidatedDeck{
		JSON:       encoded,
		Format:     "Dice!",
		Groups:     groups,
		Items:      items,
		Warnings:   warnings,
		CleanStats: cleanStats,
	}, nil
}

func normalizeDeckAIKeys(deck map[string]any) ([]string, bool, error) {
	value, ok := deck["_keys"]
	if !ok {
		return nil, false, nil
	}
	list, err := normalizeDeckAIStringList("_keys", value)
	if err != nil {
		return nil, false, err
	}
	if len(list) > deckAIMaxKeys {
		return nil, false, fmt.Errorf("_keys 超过 %d 个", deckAIMaxKeys)
	}
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, key := range list {
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, false, errors.New("_keys 不能包含空组名")
		}
		if strings.HasPrefix(key, "_") {
			return nil, false, fmt.Errorf("_keys 不能引用元数据键: %s", key)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	if len(out) == 0 {
		// 空 _keys 会让 Dice! 把所有组标记为不可见，按未声明处理。
		return nil, false, nil
	}
	return out, true, nil
}

func normalizeDeckAIStringList(name string, value any) ([]string, error) {
	switch list := value.(type) {
	case []string:
		for _, item := range list {
			if len([]rune(item)) > deckAIMaxItemRunes {
				return nil, fmt.Errorf("牌组 %s 的单条内容超过 %d 字符", name, deckAIMaxItemRunes)
			}
		}
		return append([]string(nil), list...), nil
	case []any:
		out := make([]string, 0, len(list))
		for i, raw := range list {
			item, ok := raw.(string)
			if !ok {
				return nil, fmt.Errorf("牌组 %s 的第 %d 条不是字符串", name, i+1)
			}
			if len([]rune(item)) > deckAIMaxItemRunes {
				return nil, fmt.Errorf("牌组 %s 的单条内容超过 %d 字符", name, deckAIMaxItemRunes)
			}
			out = append(out, item)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("牌组 %s 的值必须是字符串数组", name)
	}
}
