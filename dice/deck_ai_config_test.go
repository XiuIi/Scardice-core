package dice

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeckAIConfigProviderKeyRetention(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())

	view, err := m.UpsertProvider(DeckAIProviderInput{
		Name:       "DeepSeek",
		BaseURL:    "https://api.deepseek.com",
		APIKey:     "sk-test-key",
		APIFormat:  "openai",
		TimeoutSec: 120,
	})
	if err != nil {
		t.Fatalf("create provider: %v", err)
	}
	if len(view.Providers) != 1 {
		t.Fatalf("providers = %d, want 1", len(view.Providers))
	}
	pid := view.Providers[0].ID
	if !view.Providers[0].HasKey {
		t.Fatal("hasKey should be true after saving key")
	}
	if view.Providers[0].BaseURL != "https://api.deepseek.com/v1" {
		t.Fatalf("baseUrl = %q, want normalized /v1", view.Providers[0].BaseURL)
	}

	// 空 Key 保存必须保留原 Key，不能把密钥清掉。
	view, err = m.UpsertProvider(DeckAIProviderInput{
		ID:         pid,
		Name:       "DeepSeek 改名",
		BaseURL:    "https://api.deepseek.com",
		TimeoutSec: 60,
	})
	if err != nil {
		t.Fatalf("update provider: %v", err)
	}
	if !view.Providers[0].HasKey {
		t.Fatal("empty apiKey must retain the saved key")
	}
	if view.Providers[0].Name != "DeepSeek 改名" {
		t.Fatalf("name = %q", view.Providers[0].Name)
	}

	// 显式清空。
	view, err = m.ClearProviderKey(pid)
	if err != nil {
		t.Fatalf("clear key: %v", err)
	}
	if view.Providers[0].HasKey {
		t.Fatal("hasKey should be false after clearKey")
	}
}

func TestDeckAIConfigProviderCacheInvalidation(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	view, err := m.UpsertProvider(DeckAIProviderInput{
		Name: "Local", BaseURL: "http://127.0.0.1:11434", TimeoutSec: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	pid := view.Providers[0].ID
	m.mu.Lock()
	m.config.Providers[0].ModelsCache = &DeckAIModelsCache{Items: []string{"a"}}
	m.mu.Unlock()

	// 只改名称和超时，缓存保留。
	view, err = m.UpsertProvider(DeckAIProviderInput{
		ID: pid, Name: "Local 2", BaseURL: "http://127.0.0.1:11434", TimeoutSec: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Providers[0].ModelsCache == nil {
		t.Fatal("name/timeout change must keep models cache")
	}

	// 改地址，缓存清空。
	view, err = m.UpsertProvider(DeckAIProviderInput{
		ID: pid, Name: "Local 2", BaseURL: "http://127.0.0.1:8080", TimeoutSec: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Providers[0].ModelsCache != nil {
		t.Fatal("baseUrl change must clear models cache")
	}
}

func TestDeckAIConfigPresetRules(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	view, err := m.UpsertProvider(DeckAIProviderInput{
		Name: "DeepSeek", BaseURL: "https://api.deepseek.com", TimeoutSec: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	pid := view.Providers[0].ID

	view, err = m.UpsertPreset(DeckAIPresetInput{ProviderID: pid, Model: "deepseek-chat"})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Presets) != 1 {
		t.Fatalf("presets = %d, want 1", len(view.Presets))
	}
	firstID := view.Presets[0].ID
	if view.Presets[0].Label != "deepseek-chat" {
		t.Fatalf("label = %q, want model fallback", view.Presets[0].Label)
	}
	// 第一条 preset 自动成为当前模型。
	if view.ActivePresetID != firstID {
		t.Fatalf("activePresetId = %q, want first preset", view.ActivePresetID)
	}

	// 同连接同模型重复保存只更新 label，不新增。
	view, err = m.UpsertPreset(DeckAIPresetInput{
		ProviderID: pid, Model: "deepseek-chat", Label: "DeepSeek Chat",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Presets) != 1 {
		t.Fatalf("duplicate preset created, presets = %d", len(view.Presets))
	}
	if view.Presets[0].Label != "DeepSeek Chat" {
		t.Fatalf("label = %q", view.Presets[0].Label)
	}

	// 第二条不 activate 时不能抢当前模型。
	view, err = m.UpsertPreset(DeckAIPresetInput{ProviderID: pid, Model: "deepseek-reasoner"})
	if err != nil {
		t.Fatal(err)
	}
	if view.ActivePresetID != firstID {
		t.Fatalf("activePresetId changed without activate")
	}
	secondID := view.Presets[1].ID

	view, err = m.ActivatePreset(secondID)
	if err != nil {
		t.Fatal(err)
	}
	if view.ActivePresetID != secondID {
		t.Fatalf("activePresetId = %q, want %q", view.ActivePresetID, secondID)
	}

	// 删除当前模型必须置空，不能静默切换。
	view, err = m.DeletePreset(secondID)
	if err != nil {
		t.Fatal(err)
	}
	if view.ActivePresetID != "" {
		t.Fatalf("activePresetId = %q, want empty", view.ActivePresetID)
	}
}

func TestDeckAIConfigDeleteProviderWithPresetRejected(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	view, _ := m.UpsertProvider(DeckAIProviderInput{
		Name: "P", BaseURL: "https://example.com", TimeoutSec: 120,
	})
	pid := view.Providers[0].ID
	view, _ = m.UpsertPreset(DeckAIPresetInput{ProviderID: pid, Model: "m1"})
	mid := view.Presets[0].ID

	if _, err := m.DeleteProvider(pid); err == nil {
		t.Fatal("delete provider referenced by preset must fail")
	} else if !strings.Contains(err.Error(), "m1") {
		t.Fatalf("error should list referencing preset, got %v", err)
	}
	if _, err := m.DeletePreset(mid); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DeleteProvider(pid); err != nil {
		t.Fatalf("delete provider after preset removed: %v", err)
	}
}

func TestDeckAIConfigPersistenceAndPermissions(t *testing.T) {
	dir := t.TempDir()
	m := NewDeckAIManager(dir)
	view, err := m.UpsertProvider(DeckAIProviderInput{
		Name: "P", BaseURL: "https://example.com", APIKey: "sk-secret", TimeoutSec: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	view, err = m.UpsertPreset(DeckAIPresetInput{
		ProviderID: view.Providers[0].ID, Model: "m1", Label: "M1",
	})
	if err != nil {
		t.Fatal(err)
	}
	active := view.ActivePresetID

	info, err := os.Stat(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("config mode = %o, want 600", got)
	}

	// 重新加载必须恢复连接、模型和当前模型。
	m2 := NewDeckAIManager(dir)
	view2 := m2.ConfigView()
	if len(view2.Providers) != 1 || !view2.Providers[0].HasKey {
		t.Fatal("provider/key not restored")
	}
	if len(view2.Presets) != 1 || view2.ActivePresetID != active {
		t.Fatal("preset/active not restored")
	}
	resolved, err := m2.ResolveActive()
	if err != nil {
		t.Fatal(err)
	}
	if resolved.APIKey != "sk-secret" || resolved.Model != "m1" {
		t.Fatalf("resolved = %+v", resolved)
	}
}

func TestDeckAIConfigViewNeverContainsKey(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	if _, err := m.UpsertProvider(DeckAIProviderInput{
		Name: "P", BaseURL: "https://example.com", APIKey: "sk-must-not-leak", TimeoutSec: 120,
	}); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m.ConfigView())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sk-must-not-leak") {
		t.Fatal("config view leaked api key")
	}
}

func TestDeckAIConfigKeyChangeClearsModelsCache(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	view, err := m.UpsertProvider(DeckAIProviderInput{
		Name:       "test",
		BaseURL:    "https://example.com/v1",
		APIKey:     "sk-one",
		APIFormat:  "openai",
		TimeoutSec: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	pid := view.Providers[0].ID

	setCache := func() {
		t.Helper()
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, p := range m.config.Providers {
			if p.ID == pid {
				p.ModelsCache = &DeckAIModelsCache{Items: []string{"cached-model"}}
			}
		}
		if err := m.saveLocked(m.config); err != nil {
			t.Fatal(err)
		}
	}

	setCache()
	view, err = m.UpsertProvider(DeckAIProviderInput{
		ID: pid, Name: "test", BaseURL: "https://example.com/v1",
		APIKey: "sk-one", APIFormat: "openai", TimeoutSec: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Providers[0].ModelsCache == nil {
		t.Fatal("unchanged key should keep models cache")
	}

	view, err = m.UpsertProvider(DeckAIProviderInput{
		ID: pid, Name: "test", BaseURL: "https://example.com/v1",
		APIKey: "sk-two", APIFormat: "openai", TimeoutSec: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Providers[0].ModelsCache != nil {
		t.Fatal("changing key should clear models cache")
	}
}

func TestDeckAIConfigCorruptFileDoesNotCrashOrOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	broken := []byte("schemaVersion: [not-a-number\n")
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewDeckAIManager(dir)
	if m.ConfigError() == "" {
		t.Fatal("configError should be set for corrupt file")
	}
	view := m.ConfigView()
	if !view.Enabled || len(view.Providers) != 0 {
		t.Fatalf("corrupt config should fall back to defaults, got %+v", view)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("corrupt config should be renamed away, stat err = %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	backupPath := ""
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "config.yaml.corrupt-") {
			backupPath = filepath.Join(dir, entry.Name())
			break
		}
	}
	if backupPath == "" {
		t.Fatal("corrupt config backup not found")
	}
	after, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(broken) {
		t.Fatal("corrupt config backup content changed")
	}
	if _, err := m.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("saving after corrupt load should create a fresh config: %v", err)
	}
}

func TestDeckAIConfigResolveRequiresActivePreset(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	if _, err := m.ResolveActive(); err == nil {
		t.Fatal("resolve without active preset must fail")
	}
	if _, err := m.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ResolveActive(); err == nil {
		t.Fatal("resolve when disabled must fail")
	}
}

func TestDeckAIConfigProviderAndPresetLimits(t *testing.T) {
	m := NewDeckAIManager(t.TempDir())
	for i := 0; i < deckAIMaxProviders; i++ {
		if _, err := m.UpsertProvider(DeckAIProviderInput{
			Name: "P", BaseURL: "https://example.com", TimeoutSec: 120,
		}); err != nil {
			t.Fatalf("provider %d: %v", i, err)
		}
	}
	if _, err := m.UpsertProvider(DeckAIProviderInput{
		Name: "P", BaseURL: "https://example.com", TimeoutSec: 120,
	}); err == nil {
		t.Fatal("provider limit not enforced")
	}
}

func TestDeckAILimitsDefaultsAndClamp(t *testing.T) {
	defaults := sanitizeDeckAILimits(DeckAILimits{})
	if defaults.MaxSourceKB != 8192 || defaults.ParserTimeoutSec != 60 ||
		defaults.JobTimeoutSec != 1800 || defaults.ParserMaxTokens != 16384 ||
		defaults.DirectMaxTokens != 32768 {
		t.Fatalf("defaults = %+v", defaults)
	}

	tight := sanitizeDeckAILimits(DeckAILimits{
		MaxSourceKB:      999999,
		ParserTimeoutSec: 1,
		ParserMaxTokens:  1,
		DirectMaxTokens:  9999999,
	})
	if tight.MaxSourceKB != 32768 {
		t.Fatalf("MaxSourceKB = %d, want 32768", tight.MaxSourceKB)
	}
	if tight.ParserTimeoutSec != 5 {
		t.Fatalf("ParserTimeoutSec = %d, want 5", tight.ParserTimeoutSec)
	}
	if tight.ParserMaxTokens != 1024 {
		t.Fatalf("ParserMaxTokens = %d, want 1024", tight.ParserMaxTokens)
	}
	if tight.DirectMaxTokens != 131072 {
		t.Fatalf("DirectMaxTokens = %d, want 131072", tight.DirectMaxTokens)
	}
}
