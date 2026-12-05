package dice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	deckAISandboxHardTimeout  = 62 * time.Second
	deckAISandboxMaxOutput    = 32 << 20
	deckAISandboxMaxStderr    = 64 << 10
	deckAISandboxMaxCodeBytes = 64 << 10
	deckAISandboxMaxSource    = 8 << 20
)

type DeckAISandboxLimits struct {
	MaxOutputBytes int `json:"maxOutputBytes"`
	TimeoutMS      int `json:"timeoutMs"`
	MaxSourceBytes int `json:"maxSourceBytes,omitempty"`
	MaxCodeBytes   int `json:"maxCodeBytes,omitempty"`
}

type DeckAISandboxInput struct {
	Code   string              `json:"code"`
	Source string              `json:"source"`
	Meta   map[string]any      `json:"meta"`
	Limits DeckAISandboxLimits `json:"limits"`
}

type DeckAISandboxOutput struct {
	OK       bool           `json:"ok"`
	Deck     map[string]any `json:"deck,omitempty"`
	Warnings []string       `json:"warnings,omitempty"`
	Logs     []string       `json:"logs,omitempty"`
	Error    string         `json:"error,omitempty"`
}

// deckAISandboxSpawn 在测试中可以替换成辅助测试进程。
var deckAISandboxSpawn = func() (string, []string, []string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", nil, nil, errors.New("无法定位主程序路径")
	}
	return exe, []string{"__deck_ai_sandbox"}, nil, nil
}

// RunDeckAISandbox 在独立子进程中执行 AI 生成的解析器。
// 子进程不继承环境变量，硬超时后杀整个进程组；stdout 超过 20MB 直接失败。
func RunDeckAISandbox(ctx context.Context, input DeckAISandboxInput) (*DeckAISandboxOutput, error) {
	if len(input.Code) == 0 {
		return nil, errors.New("解析器代码为空")
	}
	maxCodeBytes := input.Limits.MaxCodeBytes
	if maxCodeBytes <= 0 {
		maxCodeBytes = deckAISandboxMaxCodeBytes
	}
	maxSourceBytes := input.Limits.MaxSourceBytes
	if maxSourceBytes <= 0 {
		maxSourceBytes = deckAISandboxMaxSource
	}
	if len(input.Code) > maxCodeBytes {
		return nil, fmt.Errorf("解析器代码超过 %dKB", maxCodeBytes>>10)
	}
	if len(input.Source) > maxSourceBytes {
		return nil, fmt.Errorf("源文本超过 %dKB", maxSourceBytes>>10)
	}
	if input.Limits.MaxOutputBytes <= 0 {
		input.Limits.MaxOutputBytes = deckAISandboxMaxOutput
	}
	if input.Limits.TimeoutMS <= 0 {
		input.Limits.TimeoutMS = 10000
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, errors.New("构造沙箱输入失败")
	}
	exe, args, env, err := deckAISandboxSpawn()
	if err != nil {
		return nil, err
	}

	hardTimeout := deckAISandboxHardTimeout
	if input.Limits.TimeoutMS > 0 {
		hardTimeout = time.Duration(input.Limits.TimeoutMS)*time.Millisecond + 2*time.Second
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, hardTimeout)
	defer cancel()
	cmd := exec.CommandContext(timeoutCtx, exe, args...)
	cmd.Cancel = func() error {
		return killDeckAISandboxGroup(cmd)
	}
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = bytes.NewReader(payload)
	stdout := &deckAILimitedBuffer{limit: input.Limits.MaxOutputBytes}
	stderr := &deckAITailBuffer{limit: deckAISandboxMaxStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	} else {
		// 子进程只通过 stdin/stdout 通信，不需要父进程环境，避免凭据泄漏。
		cmd.Env = []string{}
	}
	setDeckAISandboxProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动解析器进程失败: %v", err)
	}
	waitErr := cmd.Wait()
	if timeoutCtx.Err() == context.DeadlineExceeded {
		return nil, errors.New("解析器执行超时")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if waitErr != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = waitErr.Error()
		}
		return nil, fmt.Errorf("解析器进程异常退出: %s", deckAITruncate(detail, 4096))
	}
	if stdout.Overflow() {
		return nil, errors.New("解析器输出超过 20MB")
	}
	var out DeckAISandboxOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return nil, errors.New("解析器输出不是合法 JSON")
	}
	return &out, nil
}

type deckAILimitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *deckAILimitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() >= b.limit {
		b.overflow = true
		return len(p), nil
	}
	remain := b.limit - b.buf.Len()
	if len(p) > remain {
		_, _ = b.buf.Write(p[:remain])
		b.overflow = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *deckAILimitedBuffer) Bytes() []byte {
	return b.buf.Bytes()
}

func (b *deckAILimitedBuffer) Overflow() bool {
	return b.overflow
}

type deckAITailBuffer struct {
	buf   []byte
	limit int
}

func (b *deckAITailBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.limit {
		b.buf = b.buf[len(b.buf)-b.limit:]
	}
	return len(p), nil
}

func (b *deckAITailBuffer) String() string {
	return string(b.buf)
}
