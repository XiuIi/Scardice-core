package dice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	deckAIModelsTimeout  = 10 * time.Second
	deckAIModelsMaxBody  = 2 << 20
	deckAIModelsMaxItems = 500
	deckAIErrorBodyLimit = 1024
)

type DeckAIModelsResult struct {
	Items     []string  `json:"items"`
	FetchedAt time.Time `json:"fetchedAt"`
	Cached    bool      `json:"cached"`
}

// newDeckAIHTTPClient 使用独立 Transport，不继承全局 http.DefaultClient。
// 本机模型通过 ProxyFromEnvironment + NO_PROXY 直连。
func newDeckAIHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ForceAttemptHTTP2:     true,
			DisableKeepAlives:     true,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: timeout,
		},
	}
}

func (m *DeckAIManager) FetchModels(id string, refresh bool) (*DeckAIModelsResult, error) {
	m.mu.RLock()
	var provider *DeckAIProvider
	for _, p := range m.config.Providers {
		if p.ID == id {
			cp := *p
			if p.ModelsCache != nil {
				cache := *p.ModelsCache
				cache.Items = append([]string(nil), p.ModelsCache.Items...)
				cp.ModelsCache = &cache
			}
			provider = &cp
			break
		}
	}
	m.mu.RUnlock()
	if provider == nil {
		return nil, errors.New("连接不存在")
	}
	if !refresh && provider.ModelsCache != nil {
		return &DeckAIModelsResult{
			Items:     provider.ModelsCache.Items,
			FetchedAt: provider.ModelsCache.FetchedAt,
			Cached:    true,
		}, nil
	}
	return m.refreshModels(provider)
}

func (m *DeckAIManager) TestProvider(id string) (*DeckAIModelsResult, error) {
	return m.FetchModels(id, true)
}

func (m *DeckAIManager) refreshModels(provider *DeckAIProvider) (*DeckAIModelsResult, error) {
	items, err := fetchDeckAIModels(provider)
	if err != nil {
		return nil, err
	}
	fetchedAt := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()
	next := cloneDeckAIConfig(m.config)
	var target *DeckAIProvider
	for _, p := range next.Providers {
		if p.ID == provider.ID {
			target = p
			break
		}
	}
	if target == nil {
		return nil, errors.New("连接已被删除")
	}
	// 请求期间用户改了地址或协议，旧结果不能写进新配置的缓存。
	if target.BaseURL != provider.BaseURL || target.APIFormat != provider.APIFormat {
		return nil, errors.New("连接配置已变更，请重新拉取模型")
	}
	target.ModelsCache = &DeckAIModelsCache{
		FetchedAt: fetchedAt,
		Items:     items,
	}
	if err := m.saveLocked(next); err != nil {
		return nil, err
	}
	return &DeckAIModelsResult{Items: items, FetchedAt: fetchedAt, Cached: false}, nil
}

func fetchDeckAIModels(provider *DeckAIProvider) ([]string, error) {
	endpoint := strings.TrimRight(provider.BaseURL, "/") + "/models"
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("模型列表地址不正确")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Scardice-DeckAI/1.0")
	switch provider.APIFormat {
	case DeckAIProviderFormatAnthropic:
		if provider.APIKey != "" {
			req.Header.Set("x-api-key", provider.APIKey)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
	default:
		if provider.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+provider.APIKey)
		}
	}

	client := newDeckAIHTTPClient(deckAIModelsTimeout)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求模型列表失败: %s", deckAICompactError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, deckAIModelsMaxBody+1))
	if err != nil {
		return nil, errors.New("读取模型列表响应失败")
	}
	if int64(len(body)) > deckAIModelsMaxBody {
		return nil, errors.New("模型列表响应超过 2MB")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("模型服务返回 HTTP %d，鉴权失败，请检查 API Key", resp.StatusCode)
		}
		return nil, fmt.Errorf("模型服务返回 HTTP %d: %s", resp.StatusCode, deckAIResponseSnippet(body))
	}
	return parseDeckAIModels(body)
}

func parseDeckAIModels(body []byte) ([]string, error) {
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("模型列表不是合法 JSON")
	}
	seen := map[string]bool{}
	items := make([]string, 0, len(payload.Data)+len(payload.Models))
	add := func(value string) {
		value = strings.TrimSpace(strings.TrimPrefix(value, "models/"))
		if value == "" || len([]rune(value)) > 300 {
			return
		}
		if strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return
		}
		if seen[value] {
			return
		}
		seen[value] = true
		items = append(items, value)
	}
	for _, item := range payload.Data {
		add(item.ID)
	}
	for _, item := range payload.Models {
		if item.ID != "" {
			add(item.ID)
		} else {
			add(item.Name)
		}
	}
	sort.Strings(items)
	if len(items) > deckAIModelsMaxItems {
		items = items[:deckAIModelsMaxItems]
	}
	return items, nil
}

func deckAIResponseSnippet(body []byte) string {
	text := strings.TrimSpace(string(body))
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	runes := []rune(text)
	if len(runes) > deckAIErrorBodyLimit {
		runes = runes[:deckAIErrorBodyLimit]
	}
	return string(runes)
}

func deckAICompactError(err error) string {
	text := strings.TrimSpace(err.Error())
	if len([]rune(text)) > 300 {
		text = string([]rune(text)[:300])
	}
	return text
}

const (
	deckAIChatMaxBody     = 10 << 20
	deckAIChatDefaultMax  = 16384
	deckAIChatRetryMaxGap = 10 * time.Second
)

type deckAIChatHTTPError struct {
	Status     int
	Body       string
	RetryAfter time.Duration
}

func (e *deckAIChatHTTPError) Error() string {
	if e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden {
		return fmt.Sprintf("模型服务返回 HTTP %d，鉴权失败，请检查 API Key", e.Status)
	}
	return fmt.Sprintf("模型服务返回 HTTP %d: %s", e.Status, e.Body)
}

type deckAIChatResult struct {
	Content      string
	TokensIn     int
	TokensOut    int
	FinishReason string
}

type deckAITruncatedError struct {
	FinishReason string
	MaxTokens    int
	TokensIn     int
	TokensOut    int
}

func (e *deckAITruncatedError) Error() string {
	if e == nil {
		return "模型输出被截断"
	}
	return fmt.Sprintf("模型输出被截断（finish_reason=%s，max_tokens=%d，tokens %d/%d）",
		e.FinishReason, e.MaxTokens, e.TokensIn, e.TokensOut)
}

func deckAITokenLimitError(body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "max_tokens") || strings.Contains(lower, "max_completion_tokens")
}

func deckAIUseCompletionTokensError(body string) bool {
	lower := strings.ToLower(body)
	if !strings.Contains(lower, "max_completion_tokens") {
		return false
	}
	return strings.Contains(lower, "not supported") ||
		strings.Contains(lower, "unsupported") ||
		strings.Contains(lower, "use 'max_completion_tokens'") ||
		strings.Contains(lower, "use \"max_completion_tokens\"") ||
		strings.Contains(lower, "instead")
}

// DeckAIChat 调用当前模型。temperature=0；遇到不支持 temperature 的模型，
// 去掉参数重试一次。网络错误、5xx、429 各重试一次。
func (m *DeckAIManager) DeckAIChat(ctx context.Context, cfg *DeckAIResolvedConfig, system, user string, maxTokens int) (*deckAIChatResult, error) {
	if cfg == nil {
		return nil, errors.New("模型配置为空")
	}
	if maxTokens <= 0 {
		maxTokens = deckAIChatDefaultMax
	}
	includeTemperature := true
	useCompletionTokens := false
	retried := false
	tokenRetries := 0
	for {
		result, err := m.deckAIChatOnce(ctx, cfg, system, user, maxTokens, includeTemperature, useCompletionTokens)
		if err == nil {
			return result, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var httpErr *deckAIChatHTTPError
		if errors.As(err, &httpErr) {
			if httpErr.Status == http.StatusBadRequest && includeTemperature &&
				strings.Contains(strings.ToLower(httpErr.Body), "temperature") {
				includeTemperature = false
				continue
			}
			// 部分 reasoning 模型只接受 max_completion_tokens。
			if httpErr.Status == http.StatusBadRequest && !useCompletionTokens &&
				cfg.APIFormat != DeckAIProviderFormatAnthropic &&
				deckAIUseCompletionTokensError(httpErr.Body) {
				useCompletionTokens = true
				continue
			}
			// 模型输出上限低于配置时，降一档重试，避免直接 400。
			if httpErr.Status == http.StatusBadRequest && tokenRetries < 3 &&
				maxTokens > 4096 && deckAITokenLimitError(httpErr.Body) {
				maxTokens /= 2
				tokenRetries++
				continue
			}
			if httpErr.Status == http.StatusUnauthorized || httpErr.Status == http.StatusForbidden ||
				httpErr.Status == http.StatusBadRequest {
				return nil, err
			}
			if retried {
				return nil, err
			}
			if httpErr.Status == http.StatusTooManyRequests {
				delay := httpErr.RetryAfter
				if delay <= 0 {
					delay = time.Second
				}
				if delay > deckAIChatRetryMaxGap {
					delay = deckAIChatRetryMaxGap
				}
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				case <-timer.C:
				}
				retried = true
				continue
			}
			if httpErr.Status >= 500 {
				retried = true
				continue
			}
			return nil, err
		}
		if retried {
			return nil, err
		}
		retried = true
	}
}

func (m *DeckAIManager) deckAIChatOnce(
	ctx context.Context,
	cfg *DeckAIResolvedConfig,
	system, user string,
	maxTokens int,
	includeTemperature bool,
	useCompletionTokens bool,
) (*deckAIChatResult, error) {
	endpoint := strings.TrimRight(cfg.BaseURL, "/") + "/chat/completions"
	if cfg.APIFormat == DeckAIProviderFormatAnthropic {
		endpoint = strings.TrimRight(cfg.BaseURL, "/") + "/messages"
	}

	var payload map[string]any
	if cfg.APIFormat == DeckAIProviderFormatAnthropic {
		payload = map[string]any{
			"model":      cfg.Model,
			"system":     system,
			"messages":   []map[string]string{{"role": "user", "content": user}},
			"max_tokens": maxTokens,
		}
	} else {
		tokenField := "max_tokens"
		if useCompletionTokens {
			tokenField = "max_completion_tokens"
		}
		payload = map[string]any{
			"model": cfg.Model,
			"messages": []map[string]string{
				{"role": "system", "content": system},
				{"role": "user", "content": user},
			},
			tokenField: maxTokens,
		}
	}
	if includeTemperature {
		payload["temperature"] = 0
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("构造模型请求失败")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("模型请求地址不正确")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Scardice-DeckAI/1.0")
	if cfg.APIFormat == DeckAIProviderFormatAnthropic {
		if cfg.APIKey != "" {
			req.Header.Set("x-api-key", cfg.APIKey)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
	} else if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	client := newDeckAIHTTPClient(timeout)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求模型失败: %s", deckAICompactError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, deckAIChatMaxBody+1))
	if err != nil {
		return nil, errors.New("读取模型响应失败")
	}
	if int64(len(raw)) > deckAIChatMaxBody {
		return nil, errors.New("模型响应超过 10MB")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &deckAIChatHTTPError{
			Status:     resp.StatusCode,
			Body:       deckAIResponseSnippet(raw),
			RetryAfter: parseDeckAIRetryAfter(resp.Header.Get("Retry-After")),
		}
	}

	var result *deckAIChatResult
	if cfg.APIFormat == DeckAIProviderFormatAnthropic {
		result, err = parseDeckAIAnthropicResponse(raw)
	} else {
		result, err = parseDeckAIOpenAIResponse(raw)
	}
	if err != nil {
		var truncated *deckAITruncatedError
		if errors.As(err, &truncated) {
			truncated.MaxTokens = maxTokens
		}
	}
	return result, err
}

func parseDeckAIOpenAIResponse(raw []byte) (*deckAIChatResult, error) {
	var payload struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("模型响应不是合法 JSON")
	}
	if len(payload.Choices) == 0 {
		return nil, errors.New("模型没有返回内容")
	}
	choice := payload.Choices[0]
	if choice.FinishReason == "length" {
		return nil, &deckAITruncatedError{
			FinishReason: choice.FinishReason,
			TokensIn:     payload.Usage.PromptTokens,
			TokensOut:    payload.Usage.CompletionTokens,
		}
	}
	if strings.TrimSpace(choice.Message.Content) == "" {
		return nil, errors.New("模型没有返回内容")
	}
	return &deckAIChatResult{
		Content:      choice.Message.Content,
		TokensIn:     payload.Usage.PromptTokens,
		TokensOut:    payload.Usage.CompletionTokens,
		FinishReason: choice.FinishReason,
	}, nil
}

func parseDeckAIAnthropicResponse(raw []byte) (*deckAIChatResult, error) {
	var payload struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("模型响应不是合法 JSON")
	}
	if payload.StopReason == "max_tokens" {
		return nil, &deckAITruncatedError{
			FinishReason: payload.StopReason,
			TokensIn:     payload.Usage.InputTokens,
			TokensOut:    payload.Usage.OutputTokens,
		}
	}
	var builder strings.Builder
	for _, part := range payload.Content {
		if part.Type == "text" {
			builder.WriteString(part.Text)
		}
	}
	content := builder.String()
	if strings.TrimSpace(content) == "" {
		return nil, errors.New("模型没有返回内容")
	}
	return &deckAIChatResult{
		Content:      content,
		TokensIn:     payload.Usage.InputTokens,
		TokensOut:    payload.Usage.OutputTokens,
		FinishReason: payload.StopReason,
	}, nil
}

func parseDeckAIRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if t, err := http.ParseTime(value); err == nil {
		delay := time.Until(t)
		if delay < 0 {
			return 0
		}
		return delay
	}
	return 0
}
