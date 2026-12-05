package dice

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	DeckAIConfigSchemaVersion = 1

	DeckAIProviderFormatOpenAI    = "openai"
	DeckAIProviderFormatAnthropic = "anthropic"

	deckAIMaxProviders = 10
	deckAIMaxPresets   = 50
)

// DeckAILimits 是服务端限额，只在 data/deck_ai/config.yaml 中调整。
type DeckAILimits struct {
	MaxUploadMB      int64 `yaml:"maxUploadMB" json:"maxUploadMB"`
	MaxExtractedMB   int64 `yaml:"maxExtractedMB" json:"maxExtractedMB"`
	MaxSourceKB      int64 `yaml:"maxSourceKB" json:"maxSourceKB"`
	MaxSampleKB      int64 `yaml:"maxSampleKB" json:"maxSampleKB"`
	ParserTimeoutSec int   `yaml:"parserTimeoutSec" json:"parserTimeoutSec"`
	JobTimeoutSec    int   `yaml:"jobTimeoutSec" json:"jobTimeoutSec"`
	MaxParserCodeKB  int64 `yaml:"maxParserCodeKB" json:"maxParserCodeKB"`
	MaxOutputMB      int64 `yaml:"maxOutputMB" json:"maxOutputMB"`
	ParserMaxTokens  int   `yaml:"parserMaxTokens" json:"parserMaxTokens"`
	DirectMaxTokens  int   `yaml:"directMaxTokens" json:"directMaxTokens"`
}

func DefaultDeckAILimits() DeckAILimits {
	return DeckAILimits{
		MaxUploadMB:      64,
		MaxExtractedMB:   64,
		MaxSourceKB:      8192,
		MaxSampleKB:      32,
		ParserTimeoutSec: 60,
		JobTimeoutSec:    1800,
		MaxParserCodeKB:  64,
		MaxOutputMB:      32,
		ParserMaxTokens:  16384,
		DirectMaxTokens:  32768,
	}
}

type DeckAIModelsCache struct {
	FetchedAt time.Time `yaml:"fetchedAt" json:"fetchedAt"`
	Items     []string  `yaml:"items" json:"items"`
}

// DeckAIProvider 保存连接信息。APIKey 只存在于配置文件和解析后的快照中，
// 所有 HTTP/JSON 视图都必须使用脱敏类型。
type DeckAIProvider struct {
	ID          string             `yaml:"id" json:"id"`
	Name        string             `yaml:"name" json:"name"`
	BaseURL     string             `yaml:"baseUrl" json:"baseUrl"`
	APIKey      string             `yaml:"apiKey" json:"-"`
	APIFormat   string             `yaml:"apiFormat" json:"apiFormat"`
	TimeoutSec  int                `yaml:"timeoutSec" json:"timeoutSec"`
	ModelsCache *DeckAIModelsCache `yaml:"modelsCache,omitempty" json:"modelsCache,omitempty"`
}

type DeckAIPreset struct {
	ID         string `yaml:"id" json:"id"`
	Label      string `yaml:"label" json:"label"`
	ProviderID string `yaml:"providerId" json:"providerId"`
	Model      string `yaml:"model" json:"model"`
}

type DeckAIConfig struct {
	SchemaVersion  int               `yaml:"schemaVersion" json:"schemaVersion"`
	Enabled        bool              `yaml:"enabled" json:"enabled"`
	ActivePresetID string            `yaml:"activePresetId" json:"activePresetId"`
	Providers      []*DeckAIProvider `yaml:"providers" json:"providers"`
	Presets        []*DeckAIPreset   `yaml:"presets" json:"presets"`
	Limits         DeckAILimits      `yaml:"limits" json:"limits"`
}

// DeckAIProviderView 永远不包含 APIKey。
type DeckAIProviderView struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	BaseURL     string             `json:"baseUrl"`
	HasKey      bool               `json:"hasKey"`
	APIFormat   string             `json:"apiFormat"`
	TimeoutSec  int                `json:"timeoutSec"`
	ModelsCache *DeckAIModelsCache `json:"modelsCache,omitempty"`
}

type DeckAIConfigView struct {
	SchemaVersion  int                   `json:"schemaVersion"`
	Enabled        bool                  `json:"enabled"`
	ActivePresetID string                `json:"activePresetId"`
	Providers      []*DeckAIProviderView `json:"providers"`
	Presets        []*DeckAIPreset       `json:"presets"`
	Limits         DeckAILimits          `json:"limits"`
	ConfigError    string                `json:"configError,omitempty"`
}

func DefaultDeckAIConfig() *DeckAIConfig {
	return &DeckAIConfig{
		SchemaVersion: DeckAIConfigSchemaVersion,
		Enabled:       true,
		Providers:     []*DeckAIProvider{},
		Presets:       []*DeckAIPreset{},
		Limits:        DefaultDeckAILimits(),
	}
}

type DeckAIProviderInput struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	BaseURL    string `json:"baseUrl"`
	APIKey     string `json:"apiKey"`
	ClearKey   bool   `json:"clearKey"`
	APIFormat  string `json:"apiFormat"`
	TimeoutSec int    `json:"timeoutSec"`
}

type DeckAIPresetInput struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	ProviderID string `json:"providerId"`
	Model      string `json:"model"`
	Activate   bool   `json:"activate"`
}

// DeckAIResolvedConfig 是任务启动时的配置快照。任务运行期间切换模型、
// 删除 preset 或清空 Key 都不影响这份快照。
type DeckAIResolvedConfig struct {
	ProviderID   string
	ProviderName string
	BaseURL      string
	APIKey       string
	APIFormat    string
	Timeout      time.Duration
	PresetID     string
	PresetLabel  string
	Model        string
}

type DeckAIManager struct {
	mu          sync.RWMutex
	dir         string
	configPath  string
	config      *DeckAIConfig
	configError string

	jobsDir string
	jobs    map[string]*DeckAIJob
	jobsMu  sync.RWMutex

	queue         chan *DeckAIJob
	workerOnce    sync.Once
	stop          chan struct{}
	closeOnce     sync.Once
	currentMu     sync.Mutex
	current       *DeckAIJob
	currentCancel context.CancelFunc
}

func NewDeckAIManager(dir string) *DeckAIManager {
	dir = filepath.Clean(dir)
	m := &DeckAIManager{
		dir:        dir,
		configPath: filepath.Join(dir, "config.yaml"),
		config:     DefaultDeckAIConfig(),
		jobsDir:    filepath.Join(dir, "jobs"),
		jobs:       map[string]*DeckAIJob{},
		queue:      make(chan *DeckAIJob, 128),
		stop:       make(chan struct{}),
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		m.configError = "创建配置目录失败: " + err.Error()
		return m
	}
	_ = os.MkdirAll(m.jobsDir, 0o700)
	m.load()
	m.loadJobs()
	return m
}

func (m *DeckAIManager) load() {
	data, err := os.ReadFile(m.configPath)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		m.configError = "读取配置文件失败: " + err.Error()
		return
	}
	var cfg DeckAIConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		m.quarantineCorruptConfig("配置文件解析失败，已使用默认配置: " + err.Error())
		return
	}
	if cfg.SchemaVersion > DeckAIConfigSchemaVersion {
		m.quarantineCorruptConfig("配置文件版本过新，已使用默认配置")
		return
	}
	m.config = sanitizeDeckAIConfig(&cfg)
}

// quarantineCorruptConfig 在无法解析配置时把原文件改名保留，避免后续保存
// 用默认配置静默覆盖损坏文件。改名失败时仍保留 configError，交由用户处理。
func (m *DeckAIManager) quarantineCorruptConfig(reason string) {
	backup := m.configPath + ".corrupt-" + time.Now().Format("20060102-150405")
	if err := os.Rename(m.configPath, backup); err != nil {
		m.configError = reason + "；备份损坏配置失败: " + err.Error()
		return
	}
	m.configError = reason + "；原文件已备份为 " + filepath.Base(backup)
}

func sanitizeDeckAIConfig(cfg *DeckAIConfig) *DeckAIConfig {
	out := DefaultDeckAIConfig()
	if cfg == nil {
		return out
	}
	out.Enabled = cfg.Enabled

	providerIDs := map[string]bool{}
	for _, p := range cfg.Providers {
		if p == nil {
			continue
		}
		p.ID = strings.TrimSpace(p.ID)
		p.Name = strings.TrimSpace(p.Name)
		p.BaseURL = strings.TrimSpace(p.BaseURL)
		p.APIFormat = normalizeDeckAIAPIFormat(p.APIFormat)
		if p.ID == "" || providerIDs[p.ID] {
			continue
		}
		if p.Name == "" {
			p.Name = p.ID
		}
		if p.TimeoutSec <= 0 {
			p.TimeoutSec = 120
		}
		providerIDs[p.ID] = true
		out.Providers = append(out.Providers, p)
		if len(out.Providers) >= deckAIMaxProviders {
			break
		}
	}

	for _, p := range cfg.Presets {
		if p == nil {
			continue
		}
		p.ID = strings.TrimSpace(p.ID)
		p.ProviderID = strings.TrimSpace(p.ProviderID)
		p.Model = strings.TrimSpace(p.Model)
		p.Label = strings.TrimSpace(p.Label)
		if p.ID == "" || p.Model == "" || !providerIDs[p.ProviderID] {
			continue
		}
		if deckAIPresetExists(out.Presets, p.ID) {
			continue
		}
		if p.Label == "" {
			p.Label = p.Model
		}
		out.Presets = append(out.Presets, p)
		if len(out.Presets) >= deckAIMaxPresets {
			break
		}
	}

	if cfg.ActivePresetID != "" && deckAIPresetExists(out.Presets, cfg.ActivePresetID) {
		out.ActivePresetID = cfg.ActivePresetID
	}
	out.Limits = sanitizeDeckAILimits(cfg.Limits)
	return out
}

func sanitizeDeckAILimits(limits DeckAILimits) DeckAILimits {
	def := DefaultDeckAILimits()
	limits.MaxUploadMB = deckAIClampInt64(limits.MaxUploadMB, def.MaxUploadMB, 1, 256)
	limits.MaxExtractedMB = deckAIClampInt64(limits.MaxExtractedMB, def.MaxExtractedMB, 1, 512)
	limits.MaxSourceKB = deckAIClampInt64(limits.MaxSourceKB, def.MaxSourceKB, 64, 32768)
	limits.MaxSampleKB = deckAIClampInt64(limits.MaxSampleKB, def.MaxSampleKB, 4, 256)
	limits.ParserTimeoutSec = deckAIClampInt(limits.ParserTimeoutSec, def.ParserTimeoutSec, 5, 300)
	limits.JobTimeoutSec = deckAIClampInt(limits.JobTimeoutSec, def.JobTimeoutSec, 60, 7200)
	limits.MaxParserCodeKB = deckAIClampInt64(limits.MaxParserCodeKB, def.MaxParserCodeKB, 4, 256)
	limits.MaxOutputMB = deckAIClampInt64(limits.MaxOutputMB, def.MaxOutputMB, 1, 128)
	limits.ParserMaxTokens = deckAIClampInt(limits.ParserMaxTokens, def.ParserMaxTokens, 1024, 131072)
	limits.DirectMaxTokens = deckAIClampInt(limits.DirectMaxTokens, def.DirectMaxTokens, 1024, 131072)
	return limits
}

func deckAIClampInt64(value, def, min, max int64) int64 {
	if value <= 0 {
		value = def
	}
	if value < min {
		value = min
	}
	if value > max {
		value = max
	}
	return value
}

func deckAIClampInt(value, def, min, max int) int {
	if value <= 0 {
		value = def
	}
	if value < min {
		value = min
	}
	if value > max {
		value = max
	}
	return value
}

func deckAIPresetExists(presets []*DeckAIPreset, id string) bool {
	for _, p := range presets {
		if p != nil && p.ID == id {
			return true
		}
	}
	return false
}

func normalizeDeckAIAPIFormat(format string) string {
	if strings.EqualFold(strings.TrimSpace(format), DeckAIProviderFormatAnthropic) {
		return DeckAIProviderFormatAnthropic
	}
	return DeckAIProviderFormatOpenAI
}

// normalizeDeckAIBaseURL 去掉尾部斜杠；没有路径时补 /v1，兼容
// OpenAI/DeepSeek/Ollama/LM Studio 等常见填写方式。
func normalizeDeckAIBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("服务地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("服务地址格式不正确")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("服务地址只支持 http 或 https")
	}
	if u.Host == "" {
		return "", errors.New("服务地址缺少主机名")
	}
	if u.User != nil {
		return "", errors.New("服务地址不能包含用户名或密码")
	}
	u.Fragment = ""
	u.RawFragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "" {
		u.Path = "/v1"
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func newDeckAIID(prefix string) string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%s%08x", prefix, time.Now().UnixNano())
	}
	return prefix + hex.EncodeToString(b)
}

func (m *DeckAIManager) ConfigView() *DeckAIConfigView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.configViewLocked()
}

func (m *DeckAIManager) configViewLocked() *DeckAIConfigView {
	view := &DeckAIConfigView{
		SchemaVersion:  m.config.SchemaVersion,
		Enabled:        m.config.Enabled,
		ActivePresetID: m.config.ActivePresetID,
		Providers:      make([]*DeckAIProviderView, 0, len(m.config.Providers)),
		Presets:        make([]*DeckAIPreset, 0, len(m.config.Presets)),
		Limits:         m.config.Limits,
		ConfigError:    m.configError,
	}
	for _, p := range m.config.Providers {
		v := &DeckAIProviderView{
			ID:         p.ID,
			Name:       p.Name,
			BaseURL:    p.BaseURL,
			HasKey:     p.APIKey != "",
			APIFormat:  p.APIFormat,
			TimeoutSec: p.TimeoutSec,
		}
		if p.ModelsCache != nil {
			cache := *p.ModelsCache
			cache.Items = append([]string(nil), p.ModelsCache.Items...)
			v.ModelsCache = &cache
		}
		view.Providers = append(view.Providers, v)
	}
	for _, p := range m.config.Presets {
		cp := *p
		view.Presets = append(view.Presets, &cp)
	}
	return view
}

// Snapshot 返回配置深拷贝，供任务快照和只读场景使用。
func (m *DeckAIManager) Snapshot() *DeckAIConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneDeckAIConfig(m.config)
}

func cloneDeckAIConfig(cfg *DeckAIConfig) *DeckAIConfig {
	if cfg == nil {
		return DefaultDeckAIConfig()
	}
	out := *cfg
	out.Providers = make([]*DeckAIProvider, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		cp := *p
		if p.ModelsCache != nil {
			cache := *p.ModelsCache
			cache.Items = append([]string(nil), p.ModelsCache.Items...)
			cp.ModelsCache = &cache
		}
		out.Providers = append(out.Providers, &cp)
	}
	out.Presets = make([]*DeckAIPreset, 0, len(cfg.Presets))
	for _, p := range cfg.Presets {
		cp := *p
		out.Presets = append(out.Presets, &cp)
	}
	return &out
}

func (m *DeckAIManager) ConfigError() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.configError
}

// saveLocked 先写临时文件并落盘，rename 成功后才替换内存配置。
// 任何一步失败都不会改变 m.config。
func (m *DeckAIManager) saveLocked(next *DeckAIConfig) error {
	if err := validateDeckAIConfig(next); err != nil {
		return err
	}
	data, err := yaml.Marshal(next)
	if err != nil {
		return errors.New("序列化配置失败: " + err.Error())
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return errors.New("创建配置目录失败: " + err.Error())
	}
	tmp, err := os.CreateTemp(m.dir, ".config-*.tmp")
	if err != nil {
		return errors.New("创建临时配置文件失败: " + err.Error())
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return errors.New("设置配置文件权限失败: " + err.Error())
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return errors.New("写入配置文件失败: " + err.Error())
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return errors.New("保存配置文件失败: " + err.Error())
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return errors.New("关闭配置文件失败: " + err.Error())
	}
	if runtime.GOOS == "windows" {
		// Windows 的 rename 不能覆盖已有文件；先删旧文件再改名，
		// 首包仅 Linux，这里只保证代码可编译可运行。
		_ = os.Remove(m.configPath)
	}
	if err := os.Rename(tmpName, m.configPath); err != nil {
		_ = os.Remove(tmpName)
		return errors.New("替换配置文件失败: " + err.Error())
	}
	if err := os.Chmod(m.configPath, 0o600); err != nil {
		return errors.New("设置配置文件权限失败: " + err.Error())
	}
	m.config = next
	m.configError = ""
	return nil
}

func validateDeckAIConfig(cfg *DeckAIConfig) error {
	if cfg == nil {
		return errors.New("配置为空")
	}
	if cfg.SchemaVersion != DeckAIConfigSchemaVersion {
		return errors.New("配置版本不正确")
	}
	if len(cfg.Providers) > deckAIMaxProviders {
		return fmt.Errorf("连接数量不能超过 %d 个", deckAIMaxProviders)
	}
	if len(cfg.Presets) > deckAIMaxPresets {
		return fmt.Errorf("模型数量不能超过 %d 个", deckAIMaxPresets)
	}
	providerIDs := map[string]bool{}
	for _, p := range cfg.Providers {
		if p == nil {
			return errors.New("连接数据为空")
		}
		if p.ID == "" || providerIDs[p.ID] {
			return errors.New("连接 ID 为空或重复")
		}
		if strings.TrimSpace(p.Name) == "" {
			return errors.New("连接名称不能为空")
		}
		if _, err := normalizeDeckAIBaseURL(p.BaseURL); err != nil {
			return err
		}
		if p.APIFormat != DeckAIProviderFormatOpenAI && p.APIFormat != DeckAIProviderFormatAnthropic {
			return errors.New("连接协议不正确")
		}
		if p.TimeoutSec < 5 || p.TimeoutSec > 600 {
			return errors.New("超时时间需在 5-600 秒之间")
		}
		providerIDs[p.ID] = true
	}
	presetIDs := map[string]bool{}
	presetModels := map[string]bool{}
	for _, p := range cfg.Presets {
		if p == nil {
			return errors.New("模型数据为空")
		}
		if p.ID == "" || presetIDs[p.ID] {
			return errors.New("模型 ID 为空或重复")
		}
		if !providerIDs[p.ProviderID] {
			return errors.New("模型引用的连接不存在")
		}
		if strings.TrimSpace(p.Model) == "" {
			return errors.New("模型名不能为空")
		}
		key := p.ProviderID + "\x00" + p.Model
		if presetModels[key] {
			return errors.New("同一连接下的模型不能重复")
		}
		presetIDs[p.ID] = true
		presetModels[key] = true
	}
	if cfg.ActivePresetID != "" && !presetIDs[cfg.ActivePresetID] {
		return errors.New("当前模型不存在")
	}
	return nil
}

func (m *DeckAIManager) SetEnabled(enabled bool) (*DeckAIConfigView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := cloneDeckAIConfig(m.config)
	next.Enabled = enabled
	if err := m.saveLocked(next); err != nil {
		return nil, err
	}
	return m.configViewLocked(), nil
}

func (m *DeckAIManager) Provider(id string) *DeckAIProvider {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.config.Providers {
		if p.ID == id {
			cp := *p
			return &cp
		}
	}
	return nil
}

func (m *DeckAIManager) UpsertProvider(in DeckAIProviderInput) (*DeckAIConfigView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, errors.New("连接名称不能为空")
	}
	if len([]rune(name)) > 64 {
		return nil, errors.New("连接名称不能超过 64 个字符")
	}
	baseURL, err := normalizeDeckAIBaseURL(in.BaseURL)
	if err != nil {
		return nil, err
	}
	format := normalizeDeckAIAPIFormat(in.APIFormat)
	timeout := in.TimeoutSec
	if timeout == 0 {
		timeout = 120
	}
	if timeout < 5 || timeout > 600 {
		return nil, errors.New("超时时间需在 5-600 秒之间")
	}

	next := cloneDeckAIConfig(m.config)
	var target *DeckAIProvider
	if in.ID != "" {
		for _, p := range next.Providers {
			if p.ID == in.ID {
				target = p
				break
			}
		}
		if target == nil {
			return nil, errors.New("连接不存在")
		}
	} else {
		if len(next.Providers) >= deckAIMaxProviders {
			return nil, fmt.Errorf("连接数量不能超过 %d 个", deckAIMaxProviders)
		}
		target = &DeckAIProvider{ID: newDeckAIID("p_")}
		next.Providers = append(next.Providers, target)
	}

	keyInput := strings.TrimSpace(in.APIKey)
	keyChanged := in.ClearKey || (keyInput != "" && keyInput != target.APIKey)
	changedEndpoint := target.BaseURL != baseURL || target.APIFormat != format
	target.Name = name
	target.BaseURL = baseURL
	target.APIFormat = format
	target.TimeoutSec = timeout
	if in.ClearKey {
		target.APIKey = ""
	} else if keyInput != "" {
		target.APIKey = keyInput
	}
	if changedEndpoint || keyChanged {
		target.ModelsCache = nil
	}
	if err := m.saveLocked(next); err != nil {
		return nil, err
	}
	return m.configViewLocked(), nil
}

func (m *DeckAIManager) ClearProviderKey(id string) (*DeckAIConfigView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := cloneDeckAIConfig(m.config)
	for _, p := range next.Providers {
		if p.ID == id {
			p.APIKey = ""
			p.ModelsCache = nil
			if err := m.saveLocked(next); err != nil {
				return nil, err
			}
			return m.configViewLocked(), nil
		}
	}
	return nil, errors.New("连接不存在")
}

func (m *DeckAIManager) DeleteProvider(id string) (*DeckAIConfigView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := cloneDeckAIConfig(m.config)
	index := -1
	for i, p := range next.Providers {
		if p.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, errors.New("连接不存在")
	}
	usedBy := make([]*DeckAIPreset, 0)
	for _, p := range next.Presets {
		if p.ProviderID == id {
			usedBy = append(usedBy, p)
		}
	}
	if len(usedBy) > 0 {
		labels := make([]string, 0, len(usedBy))
		for _, p := range usedBy {
			labels = append(labels, p.Label)
		}
		sort.Strings(labels)
		return nil, fmt.Errorf("连接仍被模型引用，请先删除：%s", strings.Join(labels, "、"))
	}
	next.Providers = append(next.Providers[:index], next.Providers[index+1:]...)
	if err := m.saveLocked(next); err != nil {
		return nil, err
	}
	return m.configViewLocked(), nil
}

func (m *DeckAIManager) UpsertPreset(in DeckAIPresetInput) (*DeckAIConfigView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	providerID := strings.TrimSpace(in.ProviderID)
	model := strings.TrimSpace(in.Model)
	if providerID == "" {
		return nil, errors.New("请选择连接")
	}
	if model == "" {
		return nil, errors.New("模型名不能为空")
	}
	if len([]rune(model)) > 300 {
		return nil, errors.New("模型名不能超过 300 个字符")
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = model
	}
	if len([]rune(label)) > 64 {
		return nil, errors.New("显示名不能超过 64 个字符")
	}

	next := cloneDeckAIConfig(m.config)
	providerExists := false
	for _, p := range next.Providers {
		if p.ID == providerID {
			providerExists = true
			break
		}
	}
	if !providerExists {
		return nil, errors.New("连接不存在")
	}

	var target *DeckAIPreset
	for _, p := range next.Presets {
		if in.ID != "" && p.ID == in.ID {
			target = p
			break
		}
		if p.ProviderID == providerID && p.Model == model {
			target = p
			break
		}
	}
	if target == nil {
		if len(next.Presets) >= deckAIMaxPresets {
			return nil, fmt.Errorf("模型数量不能超过 %d 个", deckAIMaxPresets)
		}
		target = &DeckAIPreset{ID: newDeckAIID("m_")}
		next.Presets = append(next.Presets, target)
	}
	if in.ID != "" && target.ID != in.ID {
		return nil, errors.New("模型不存在")
	}
	target.Label = label
	target.ProviderID = providerID
	target.Model = model

	if next.ActivePresetID == "" || in.Activate {
		next.ActivePresetID = target.ID
	}
	if err := m.saveLocked(next); err != nil {
		return nil, err
	}
	return m.configViewLocked(), nil
}

func (m *DeckAIManager) ActivatePreset(id string) (*DeckAIConfigView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := cloneDeckAIConfig(m.config)
	for _, p := range next.Presets {
		if p.ID == id {
			next.ActivePresetID = id
			if err := m.saveLocked(next); err != nil {
				return nil, err
			}
			return m.configViewLocked(), nil
		}
	}
	return nil, errors.New("模型不存在")
}

func (m *DeckAIManager) DeletePreset(id string) (*DeckAIConfigView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := cloneDeckAIConfig(m.config)
	index := -1
	for i, p := range next.Presets {
		if p.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, errors.New("模型不存在")
	}
	next.Presets = append(next.Presets[:index], next.Presets[index+1:]...)
	if next.ActivePresetID == id {
		next.ActivePresetID = ""
	}
	if err := m.saveLocked(next); err != nil {
		return nil, err
	}
	return m.configViewLocked(), nil
}

// ResolveActive 在配置锁内生成快照，Key 只进入返回值，不写日志。
func (m *DeckAIManager) ResolveActive() (*DeckAIResolvedConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.config.Enabled {
		return nil, errors.New("AI 转换已关闭")
	}
	if m.config.ActivePresetID == "" {
		return nil, errors.New("还没有选择当前模型")
	}
	var preset *DeckAIPreset
	for _, p := range m.config.Presets {
		if p.ID == m.config.ActivePresetID {
			preset = p
			break
		}
	}
	if preset == nil {
		return nil, errors.New("当前模型不存在，请重新选择")
	}
	var provider *DeckAIProvider
	for _, p := range m.config.Providers {
		if p.ID == preset.ProviderID {
			provider = p
			break
		}
	}
	if provider == nil {
		return nil, errors.New("当前模型引用的连接不存在")
	}
	return &DeckAIResolvedConfig{
		ProviderID:   provider.ID,
		ProviderName: provider.Name,
		BaseURL:      provider.BaseURL,
		APIKey:       provider.APIKey,
		APIFormat:    provider.APIFormat,
		Timeout:      time.Duration(provider.TimeoutSec) * time.Second,
		PresetID:     preset.ID,
		PresetLabel:  preset.Label,
		Model:        preset.Model,
	}, nil
}
