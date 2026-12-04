package dice

import (
	"encoding/json"
	"sync"
	"time"
)

const (
	DeckAIJobStatusReady       = "ready"
	DeckAIJobStatusNeedAI      = "need_ai"
	DeckAIJobStatusQueued      = "queued"
	DeckAIJobStatusRunning     = "running"
	DeckAIJobStatusDone        = "done"
	DeckAIJobStatusFailed      = "failed"
	DeckAIJobStatusCancelled   = "cancelled"
	DeckAIJobStatusInterrupted = "interrupted"

	DeckAIStageCallingModel  = "calling_model"
	DeckAIStageRunningParser = "running_parser"
	DeckAIStageValidating    = "validating"
)

type DeckAICandidate struct {
	Index    int    `json:"index"`
	Path     string `json:"path"` // 相对任务目录，服务端内部使用
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Ext      string `json:"ext"`
	Score    int    `json:"score"`
	TooLarge bool   `json:"tooLarge,omitempty"`
	Warning  string `json:"warning,omitempty"`
}

type DeckAIPrecheckAttempt struct {
	Format string `json:"format"`
	OK     bool   `json:"ok"`
	Err    string `json:"err,omitempty"`
	Groups int    `json:"groups"`
	Items  int    `json:"items"`
}

type DeckAIPrecheck struct {
	Ready             bool                     `json:"ready"`
	SelectedFormat    string                   `json:"selectedFormat,omitempty"`
	SelectedCandidate int                      `json:"selectedCandidate"`
	ResultName        string                   `json:"resultName,omitempty"`
	ResultExt         string                   `json:"resultExt,omitempty"`
	Groups            int                      `json:"groups"`
	Items             int                      `json:"items"`
	Encoding          string                   `json:"encoding,omitempty"`
	Converted         bool                     `json:"converted"`
	Attempts          []*DeckAIPrecheckAttempt `json:"attempts"`
	Warnings          []string                 `json:"warnings,omitempty"`
}

type DeckAIJobModel struct {
	ProviderID   string `json:"providerId"`
	ProviderName string `json:"providerName"`
	PresetID     string `json:"presetId"`
	PresetLabel  string `json:"presetLabel"`
	Model        string `json:"model"`
	BaseURLHost  string `json:"baseUrlHost"`
}

type DeckAIJobMeta struct {
	ID             string             `json:"id"`
	Status         string             `json:"status"`
	CreatedAt      time.Time          `json:"createdAt"`
	UpdatedAt      time.Time          `json:"updatedAt"`
	SourceName     string             `json:"sourceName"`
	SourceSize     int64              `json:"sourceSize"`
	IsZip          bool               `json:"isZip"`
	Encoding       string             `json:"encoding,omitempty"`
	Converted      bool               `json:"converted"`
	CandidateIndex int                `json:"candidateIndex"`
	Candidates     []*DeckAICandidate `json:"candidates"`
	Precheck       *DeckAIPrecheck    `json:"precheck,omitempty"`
	ResultName     string             `json:"resultName,omitempty"`
	ResultExt      string             `json:"resultExt,omitempty"`
	ResultSize     int64              `json:"resultSize,omitempty"`
	Groups         int                `json:"groups,omitempty"`
	Items          int                `json:"items,omitempty"`
	Model          *DeckAIJobModel    `json:"model,omitempty"`
	Stage          string             `json:"stage,omitempty"`
	Error          string             `json:"error,omitempty"`
	Warnings       []string           `json:"warnings,omitempty"`
	Attempts       int                `json:"attempts,omitempty"`
	TokensIn       int                `json:"tokensIn,omitempty"`
	TokensOut      int                `json:"tokensOut,omitempty"`
	Extra          map[string]any     `json:"extra,omitempty"`
}

type DeckAIJob struct {
	mu       sync.Mutex
	ID       string
	Dir      string
	Meta     *DeckAIJobMeta
	resolved *DeckAIResolvedConfig
}

type DeckAIJobSummary struct {
	ID         string          `json:"id"`
	Status     string          `json:"status"`
	SourceName string          `json:"sourceName"`
	SourceSize int64           `json:"sourceSize"`
	IsZip      bool            `json:"isZip"`
	CreatedAt  time.Time       `json:"createdAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	ResultName string          `json:"resultName,omitempty"`
	ResultExt  string          `json:"resultExt,omitempty"`
	ResultSize int64           `json:"resultSize,omitempty"`
	Groups     int             `json:"groups,omitempty"`
	Items      int             `json:"items,omitempty"`
	Model      *DeckAIJobModel `json:"model,omitempty"`
	Stage      string          `json:"stage,omitempty"`
	Error      string          `json:"error,omitempty"`
	Attempts   int             `json:"attempts,omitempty"`
	TokensIn   int             `json:"tokensIn,omitempty"`
	TokensOut  int             `json:"tokensOut,omitempty"`
}

func (j *DeckAIJob) Summary() *DeckAIJobSummary {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Meta == nil {
		return nil
	}
	meta := j.Meta
	return &DeckAIJobSummary{
		ID:         meta.ID,
		Status:     meta.Status,
		SourceName: meta.SourceName,
		SourceSize: meta.SourceSize,
		IsZip:      meta.IsZip,
		CreatedAt:  meta.CreatedAt,
		UpdatedAt:  meta.UpdatedAt,
		ResultName: meta.ResultName,
		ResultExt:  meta.ResultExt,
		ResultSize: meta.ResultSize,
		Groups:     meta.Groups,
		Items:      meta.Items,
		Model:      meta.Model,
		Stage:      meta.Stage,
		Error:      meta.Error,
		Attempts:   meta.Attempts,
		TokensIn:   meta.TokensIn,
		TokensOut:  meta.TokensOut,
	}
}

func (j *DeckAIJob) MetaSnapshot() *DeckAIJobMeta {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Meta == nil {
		return nil
	}
	return cloneDeckAIJobMeta(j.Meta)
}

func cloneDeckAIJobMeta(meta *DeckAIJobMeta) *DeckAIJobMeta {
	if meta == nil {
		return nil
	}
	data, err := json.Marshal(meta)
	if err != nil {
		cp := *meta
		return &cp
	}
	var out DeckAIJobMeta
	if err := json.Unmarshal(data, &out); err != nil {
		cp := *meta
		return &cp
	}
	return &out
}
