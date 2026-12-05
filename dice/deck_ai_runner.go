package dice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func DeckAIJobIDValid(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, r := range id {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func (m *DeckAIManager) loadJobs() {
	entries, err := os.ReadDir(m.jobsDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !DeckAIJobIDValid(entry.Name()) {
			continue
		}
		id := entry.Name()
		dir := filepath.Join(m.jobsDir, id)
		data, err := os.ReadFile(filepath.Join(dir, "meta.json"))
		if err != nil {
			continue
		}
		var meta DeckAIJobMeta
		if err := json.Unmarshal(data, &meta); err != nil || meta.ID != id {
			continue
		}
		changed := false
		switch meta.Status {
		case DeckAIJobStatusQueued, DeckAIJobStatusRunning:
			meta.Status = DeckAIJobStatusInterrupted
			meta.Stage = ""
			meta.Error = "服务重启，任务已中断，请重试"
			changed = true
		case DeckAIJobStatusDone, DeckAIJobStatusReady:
			if _, err := os.Stat(filepath.Join(dir, "result.payload")); err != nil {
				meta.Status = DeckAIJobStatusFailed
				meta.Stage = ""
				meta.Error = "结果文件缺失"
				changed = true
			}
		}
		if changed {
			meta.UpdatedAt = time.Now()
			_ = writeDeckAIJobMeta(dir, &meta)
		}
		m.jobs[id] = &DeckAIJob{ID: id, Dir: dir, Meta: &meta}
	}
}

func (m *DeckAIManager) Job(id string) *DeckAIJob {
	if !DeckAIJobIDValid(id) {
		return nil
	}
	m.jobsMu.RLock()
	defer m.jobsMu.RUnlock()
	return m.jobs[id]
}

func (m *DeckAIManager) ListJobs() []*DeckAIJobSummary {
	m.jobsMu.RLock()
	jobs := make([]*DeckAIJob, 0, len(m.jobs))
	for _, job := range m.jobs {
		jobs = append(jobs, job)
	}
	m.jobsMu.RUnlock()
	out := make([]*DeckAIJobSummary, 0, len(jobs))
	for _, job := range jobs {
		if summary := job.Summary(); summary != nil {
			out = append(out, summary)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

func (m *DeckAIManager) Convert(id string) (*DeckAIJobMeta, error) {
	job := m.Job(id)
	if job == nil {
		return nil, errors.New("任务不存在")
	}
	resolved, err := m.ResolveActive()
	if err != nil {
		return nil, err
	}
	limits := m.Snapshot().Limits
	maxSourceBytes := limits.MaxSourceKB << 10
	if maxSourceBytes <= 0 {
		maxSourceBytes = deckAISandboxMaxSource
	}
	job.mu.Lock()
	if job.Meta.Status != DeckAIJobStatusNeedAI {
		job.mu.Unlock()
		return nil, errors.New("当前任务不需要 AI 转换")
	}
	source, err := os.ReadFile(filepath.Join(job.Dir, "source.txt"))
	if err != nil {
		job.mu.Unlock()
		return nil, errors.New("读取源文本失败")
	}
	if int64(len(source)) > maxSourceBytes {
		job.mu.Unlock()
		return nil, fmt.Errorf("源文本解码后超过 %dKB，无法 AI 转换，请重新导入更小的文件", maxSourceBytes>>10)
	}
	job.Meta.Status = DeckAIJobStatusQueued
	job.Meta.Stage = ""
	job.Meta.Error = ""
	job.Meta.UpdatedAt = time.Now()
	job.Meta.Model = &DeckAIJobModel{
		ProviderID:   resolved.ProviderID,
		ProviderName: resolved.ProviderName,
		PresetID:     resolved.PresetID,
		PresetLabel:  resolved.PresetLabel,
		Model:        resolved.Model,
		BaseURLHost:  deckAIURLHost(resolved.BaseURL),
	}
	job.resolved = resolved
	meta := cloneDeckAIJobMeta(job.Meta)
	_ = writeDeckAIJobMeta(job.Dir, meta)
	job.mu.Unlock()

	m.appendJobLog(id, "已加入队列，模型 %s / %s", resolved.ProviderName, resolved.Model)
	if err := m.enqueue(job); err != nil {
		m.failJob(job, err.Error())
		return nil, err
	}
	return meta, nil
}

func (m *DeckAIManager) Cancel(id string) (*DeckAIJobMeta, error) {
	job := m.Job(id)
	if job == nil {
		return nil, errors.New("任务不存在")
	}
	job.mu.Lock()
	switch job.Meta.Status {
	case DeckAIJobStatusQueued:
		job.Meta.Status = DeckAIJobStatusCancelled
		job.Meta.Stage = ""
		job.Meta.UpdatedAt = time.Now()
		meta := cloneDeckAIJobMeta(job.Meta)
		_ = writeDeckAIJobMeta(job.Dir, meta)
		job.mu.Unlock()
		m.appendJobLog(id, "已取消")
		return meta, nil
	case DeckAIJobStatusRunning:
		job.Meta.Status = DeckAIJobStatusCancelled
		job.Meta.Stage = ""
		job.Meta.UpdatedAt = time.Now()
		meta := cloneDeckAIJobMeta(job.Meta)
		_ = writeDeckAIJobMeta(job.Dir, meta)
		job.mu.Unlock()
		m.currentMu.Lock()
		if m.current == job && m.currentCancel != nil {
			m.currentCancel()
		}
		m.currentMu.Unlock()
		m.appendJobLog(id, "已取消")
		return meta, nil
	default:
		job.mu.Unlock()
		return nil, errors.New("当前状态不能取消")
	}
}

func (m *DeckAIManager) Retry(id string) (*DeckAIJobMeta, error) {
	job := m.Job(id)
	if job == nil {
		return nil, errors.New("任务不存在")
	}
	job.mu.Lock()
	status := job.Meta.Status
	model := job.Meta.Model
	job.mu.Unlock()
	if status != DeckAIJobStatusFailed && status != DeckAIJobStatusCancelled && status != DeckAIJobStatusInterrupted {
		return nil, errors.New("当前状态不能重试")
	}
	if model == nil {
		return nil, errors.New("任务缺少模型信息，无法重试")
	}
	resolved, err := m.ResolveForProvider(model.ProviderID, model.Model)
	if err != nil {
		return nil, err
	}

	job.mu.Lock()
	if job.Meta.Status != status {
		job.mu.Unlock()
		return nil, errors.New("任务状态已变化，请刷新")
	}
	job.Meta.Status = DeckAIJobStatusQueued
	job.Meta.Stage = ""
	job.Meta.Error = ""
	job.Meta.UpdatedAt = time.Now()
	job.resolved = resolved
	meta := cloneDeckAIJobMeta(job.Meta)
	_ = writeDeckAIJobMeta(job.Dir, meta)
	job.mu.Unlock()

	m.appendJobLog(id, "重试，模型 %s / %s", resolved.ProviderName, resolved.Model)
	if err := m.enqueue(job); err != nil {
		m.failJob(job, err.Error())
		return nil, err
	}
	return meta, nil
}

func (m *DeckAIManager) DeleteJob(id string) error {
	job := m.Job(id)
	if job == nil {
		return errors.New("任务不存在")
	}
	job.mu.Lock()
	if job.Meta.Status == DeckAIJobStatusRunning {
		job.mu.Unlock()
		return errors.New("任务正在运行，不能删除")
	}
	if job.Meta.Status == DeckAIJobStatusQueued {
		job.Meta.Status = DeckAIJobStatusCancelled
		job.Meta.UpdatedAt = time.Now()
		_ = writeDeckAIJobMeta(job.Dir, cloneDeckAIJobMeta(job.Meta))
	}
	job.mu.Unlock()

	m.jobsMu.Lock()
	delete(m.jobs, id)
	m.jobsMu.Unlock()
	return os.RemoveAll(job.Dir)
}

func (m *DeckAIManager) SelectCandidate(id string, index int) (*DeckAIJobMeta, error) {
	job := m.Job(id)
	if job == nil {
		return nil, errors.New("任务不存在")
	}
	limits := m.Snapshot().Limits
	maxSourceBytes := limits.MaxSourceKB << 10
	if maxSourceBytes <= 0 {
		maxSourceBytes = deckAISandboxMaxSource
	}
	job.mu.Lock()
	if job.Meta.Status != DeckAIJobStatusNeedAI && job.Meta.Status != DeckAIJobStatusReady {
		job.mu.Unlock()
		return nil, errors.New("当前状态不能切换候选")
	}
	if index < 0 || index >= len(job.Meta.Candidates) {
		job.mu.Unlock()
		return nil, errors.New("候选序号不正确")
	}
	candidate := job.Meta.Candidates[index]
	if candidate == nil || candidate.TooLarge {
		job.mu.Unlock()
		return nil, errors.New("该候选文件不可用")
	}
	job.mu.Unlock()

	precheck, text, err := runDeckAIPrecheck(job.Dir, candidate)
	if err != nil {
		return nil, err
	}

	job.mu.Lock()
	defer job.mu.Unlock()
	if job.Meta.Status != DeckAIJobStatusNeedAI && job.Meta.Status != DeckAIJobStatusReady {
		return nil, errors.New("任务状态已变化，请刷新")
	}
	if !precheck.Ready && int64(len(text)) > maxSourceBytes {
		return nil, fmt.Errorf("该候选解码后超过 %dKB，无法 AI 转换", maxSourceBytes>>10)
	}
	if err := os.WriteFile(filepath.Join(job.Dir, "source.txt"), text, 0o600); err != nil {
		return nil, errors.New("保存源文本失败: " + err.Error())
	}
	job.Meta.CandidateIndex = index
	job.Meta.Precheck = precheck
	job.Meta.Encoding = precheck.Encoding
	job.Meta.Converted = precheck.Converted
	job.Meta.UpdatedAt = time.Now()
	if precheck.Ready {
		job.Meta.Status = DeckAIJobStatusReady
		job.Meta.ResultName = precheck.ResultName
		job.Meta.ResultExt = precheck.ResultExt
		job.Meta.ResultSize = int64(len(text))
		job.Meta.Groups = precheck.Groups
		job.Meta.Items = precheck.Items
		if err := os.WriteFile(filepath.Join(job.Dir, "result.payload"), text, 0o600); err != nil {
			return nil, errors.New("保存预检结果失败: " + err.Error())
		}
	} else {
		job.Meta.Status = DeckAIJobStatusNeedAI
		job.Meta.ResultName = ""
		job.Meta.ResultExt = ""
		job.Meta.ResultSize = 0
		job.Meta.Groups = 0
		job.Meta.Items = 0
		_ = os.Remove(filepath.Join(job.Dir, "result.payload"))
	}
	meta := cloneDeckAIJobMeta(job.Meta)
	_ = writeDeckAIJobMeta(job.Dir, meta)
	return meta, nil
}

func (m *DeckAIManager) ResolveForProvider(providerID, model string) (*DeckAIResolvedConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.config.Enabled {
		return nil, errors.New("AI 转换已关闭")
	}
	if providerID == "" || model == "" {
		return nil, errors.New("任务缺少模型信息")
	}
	for _, provider := range m.config.Providers {
		if provider.ID != providerID {
			continue
		}
		return &DeckAIResolvedConfig{
			ProviderID:   provider.ID,
			ProviderName: provider.Name,
			BaseURL:      provider.BaseURL,
			APIKey:       provider.APIKey,
			APIFormat:    provider.APIFormat,
			Timeout:      time.Duration(provider.TimeoutSec) * time.Second,
			Model:        model,
		}, nil
	}
	return nil, errors.New("原模型配置已删除，无法重试")
}

func (m *DeckAIManager) enqueue(job *DeckAIJob) error {
	m.workerOnce.Do(func() {
		go m.worker()
	})
	select {
	case m.queue <- job:
		return nil
	case <-m.stop:
		return errors.New("AI 转换管理器已关闭")
	default:
		return errors.New("任务队列已满，请稍后重试")
	}
}

func (m *DeckAIManager) worker() {
	for {
		select {
		case job := <-m.queue:
			job.mu.Lock()
			status := job.Meta.Status
			job.mu.Unlock()
			if status != DeckAIJobStatusQueued {
				continue
			}
			m.runJob(job)
		case <-m.stop:
			return
		}
	}
}

// Close 停止队列 worker，只用于测试和进程退出清理。
func (m *DeckAIManager) Close() {
	m.closeOnce.Do(func() {
		close(m.stop)
	})
}

func (m *DeckAIManager) runJob(job *DeckAIJob) {
	limits := m.Snapshot().Limits
	timeout := time.Duration(limits.JobTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 900 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	m.currentMu.Lock()
	m.current = job
	m.currentCancel = cancel
	m.currentMu.Unlock()
	defer func() {
		cancel()
		m.currentMu.Lock()
		if m.current == job {
			m.current = nil
			m.currentCancel = nil
		}
		m.currentMu.Unlock()
	}()

	job.mu.Lock()
	if job.Meta.Status != DeckAIJobStatusQueued {
		job.mu.Unlock()
		return
	}
	job.Meta.Status = DeckAIJobStatusRunning
	job.Meta.Stage = DeckAIStageCallingModel
	job.Meta.Error = ""
	job.Meta.UpdatedAt = time.Now()
	resolved := job.resolved
	meta := cloneDeckAIJobMeta(job.Meta)
	_ = writeDeckAIJobMeta(job.Dir, meta)
	job.mu.Unlock()

	if resolved == nil {
		m.failJob(job, "模型配置已失效，请重试")
		return
	}
	m.appendJobLog(job.ID, "开始转换，模型 %s / %s，提示词 %s", resolved.ProviderName, resolved.Model, DeckAIPromptVersion)

	source, err := os.ReadFile(filepath.Join(job.Dir, "source.txt"))
	if err != nil {
		m.failJob(job, "读取源文本失败")
		return
	}
	sourceText := string(source)
	sourceLines := strings.Count(sourceText, "\n") + 1
	sampleKB := int(limits.MaxSampleKB)
	if sampleKB <= 0 {
		sampleKB = deckAISampleDefaultKB
	}
	infoYaml := ""
	if meta.Extra != nil {
		if value, ok := meta.Extra["infoYaml"].(string); ok {
			infoYaml = value
		}
	}
	sandboxLimits := DeckAISandboxLimits{
		MaxOutputBytes: int(limits.MaxOutputMB << 20),
		TimeoutMS:      limits.ParserTimeoutSec * 1000,
		MaxSourceBytes: int(limits.MaxSourceKB << 10),
		MaxCodeBytes:   int(limits.MaxParserCodeKB << 10),
	}
	result, err := m.TransformDeck(ctx, resolved, DeckAITransformInput{
		Source:      sourceText,
		Sample:      BuildDeckAISample(sourceText, sampleKB),
		SourceLines: sourceLines,
		Meta: map[string]any{
			"filename": meta.SourceName,
			"size":     meta.SourceSize,
			"encoding": meta.Encoding,
			"lines":    sourceLines,
		},
		Precheck:        meta.Precheck,
		InfoYaml:        infoYaml,
		SandboxLimits:   sandboxLimits,
		MaxResultBytes:  int(limits.MaxOutputMB << 20),
		ParserMaxTokens: limits.ParserMaxTokens,
		DirectMaxTokens: limits.DirectMaxTokens,
		OnAttempt: func(attempt int, elapsed time.Duration, finishReason string, tokensIn, tokensOut int, attemptErr error) {
			message := fmt.Sprintf("第 %d 次尝试：耗时 %s，finish_reason=%s，tokens %d/%d",
				attempt, elapsed.Round(time.Millisecond), finishReason, tokensIn, tokensOut)
			if attemptErr != nil {
				message += "，错误: " + deckAITruncate(attemptErr.Error(), 512)
			}
			m.appendJobLog(job.ID, "%s", message)
		},
		OnParserCode: func(code string) {
			_ = os.WriteFile(filepath.Join(job.Dir, "parser.js"), []byte(code), 0o600)
		},
		OnSandboxLogs: func(logs []string) {
			for i, line := range logs {
				if i >= 100 {
					break
				}
				m.appendJobLog(job.ID, "[沙箱] %s", deckATruncateBytes(line, 2048))
			}
		},
		OnStage: func(stage string) {
			job.mu.Lock()
			if job.Meta.Status == DeckAIJobStatusRunning {
				job.Meta.Stage = stage
				job.Meta.UpdatedAt = time.Now()
				_ = writeDeckAIJobMeta(job.Dir, cloneDeckAIJobMeta(job.Meta))
			}
			job.mu.Unlock()
		},
	})
	if err != nil {
		if ctx.Err() != nil {
			job.mu.Lock()
			cancelled := job.Meta.Status == DeckAIJobStatusCancelled
			job.mu.Unlock()
			if cancelled {
				return
			}
			m.failJob(job, "任务执行超时或被取消")
			return
		}
		m.failJob(job, err.Error())
		return
	}

	if err := os.WriteFile(filepath.Join(job.Dir, "result.payload"), result.DeckJSON, 0o600); err != nil {
		m.failJob(job, "保存转换结果失败: "+err.Error())
		return
	}
	if result.ParserCode != "" {
		_ = os.WriteFile(filepath.Join(job.Dir, "parser.js"), []byte(result.ParserCode), 0o600)
	}

	resultName := "deck.json"
	resultExt := ".json"
	if candidate := deckAICandidateAt(meta, meta.CandidateIndex); candidate != nil {
		resultName, resultExt = deckAIResultName(candidate.Name, "Dice!")
	}

	job.mu.Lock()
	if job.Meta.Status == DeckAIJobStatusCancelled {
		job.mu.Unlock()
		return
	}
	job.Meta.Status = DeckAIJobStatusDone
	job.Meta.Stage = ""
	job.Meta.Error = ""
	job.Meta.ResultName = resultName
	job.Meta.ResultExt = resultExt
	job.Meta.ResultSize = int64(len(result.DeckJSON))
	job.Meta.Groups = result.Groups
	job.Meta.Items = result.Items
	job.Meta.Attempts = result.Attempts
	job.Meta.TokensIn = result.TokensIn
	job.Meta.TokensOut = result.TokensOut
	job.Meta.Warnings =
		deckAIAppendUniqueStrings(job.Meta.Warnings, result.Warnings...)
	job.Meta.UpdatedAt = time.Now()
	meta = cloneDeckAIJobMeta(job.Meta)
	_ = writeDeckAIJobMeta(job.Dir, meta)
	job.mu.Unlock()

	m.appendJobLog(job.ID, "转换完成：%d 组 %d 条，尝试 %d 次，tokens %d/%d",
		result.Groups, result.Items, result.Attempts, result.TokensIn, result.TokensOut)
	if stats := result.CleanStats; stats.Changed > 0 || stats.Removed > 0 || stats.GroupsRemoved > 0 {
		m.appendJobLog(job.ID, "已清洗 Markdown 符号：修改 %d 条，删除空条目 %d 条，删除空组 %d 个",
			stats.Changed, stats.Removed, stats.GroupsRemoved)
	}
}

func (m *DeckAIManager) failJob(job *DeckAIJob, message string) {
	job.mu.Lock()
	if job.Meta.Status == DeckAIJobStatusCancelled {
		job.mu.Unlock()
		return
	}
	job.Meta.Status = DeckAIJobStatusFailed
	job.Meta.Stage = ""
	job.Meta.Error = message
	job.Meta.UpdatedAt = time.Now()
	meta := cloneDeckAIJobMeta(job.Meta)
	_ = writeDeckAIJobMeta(job.Dir, meta)
	job.mu.Unlock()
	m.appendJobLog(job.ID, "转换失败: %s", message)
}

func (m *DeckAIManager) appendJobLog(jobID, format string, args ...any) {
	path := filepath.Join(m.jobsDir, jobID, "job.log")
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	line := time.Now().Format("2006-01-02 15:04:05") + " " + fmt.Sprintf(format, args...) + "\n"
	_, _ = f.WriteString(line)
	_ = f.Close()
}

func deckAICandidateAt(meta *DeckAIJobMeta, index int) *DeckAICandidate {
	if meta == nil || index < 0 || index >= len(meta.Candidates) {
		return nil
	}
	return meta.Candidates[index]
}

func deckAIURLHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

func deckAIAppendUniqueStrings(base []string, values ...string) []string {
	seen := make(map[string]bool, len(base))
	for _, value := range base {
		seen[value] = true
	}
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		base = append(base, value)
	}
	return base
}
