package dice

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/dop251/goja"
)

const (
	deckAISandboxChildMaxInput = 24 << 20
	deckAISandboxMaxLogLines   = 200
	deckAISandboxMaxLogBytes   = 256 << 10
)

type deckAISandboxChildInput struct {
	Code   string              `json:"code"`
	Source string              `json:"source"`
	Meta   map[string]any      `json:"meta"`
	Limits DeckAISandboxLimits `json:"limits"`
}

// RunDeckAISandboxChild 是主程序隐藏入口 __deck_ai_sandbox 的实现。
// 只读 stdin，只写 stdout；不初始化日志、配置和数据库。
func RunDeckAISandboxChild(stdin io.Reader, stdout, _ io.Writer) (exitCode int) {
	exitCode = 0
	defer func() {
		if r := recover(); r != nil {
			writeDeckAISandboxResult(stdout, &DeckAISandboxOutput{
				Error: fmt.Sprintf("解析器进程 panic: %v", r),
			})
		}
	}()

	data, err := io.ReadAll(io.LimitReader(stdin, deckAISandboxChildMaxInput+1))
	if err != nil {
		writeDeckAISandboxResult(stdout, &DeckAISandboxOutput{Error: "读取沙箱输入失败"})
		return
	}
	if len(data) > deckAISandboxChildMaxInput {
		writeDeckAISandboxResult(stdout, &DeckAISandboxOutput{Error: "沙箱输入超过 8MB"})
		return
	}
	var input deckAISandboxChildInput
	if err := json.Unmarshal(data, &input); err != nil {
		writeDeckAISandboxResult(stdout, &DeckAISandboxOutput{Error: "沙箱输入不是合法 JSON"})
		return
	}
	writeDeckAISandboxResult(stdout, runDeckAISandboxChild(input))
	return
}

func runDeckAISandboxChild(input deckAISandboxChildInput) (out *DeckAISandboxOutput) {
	out = &DeckAISandboxOutput{}
	defer func() {
		if r := recover(); r != nil {
			out = &DeckAISandboxOutput{Error: fmt.Sprintf("解析器进程 panic: %v", r)}
		}
	}()
	if strings.TrimSpace(input.Code) == "" {
		out.Error = "解析器代码为空"
		return
	}
	logs := &deckAISandboxLogs{}
	rt := goja.New()
	rt.SetMaxCallStackSize(2048)

	console := rt.NewObject()
	logFn := func(call goja.FunctionCall) goja.Value {
		parts := make([]string, 0, len(call.Arguments))
		for _, arg := range call.Arguments {
			parts = append(parts, arg.String())
		}
		logs.add(strings.Join(parts, " "))
		return goja.Undefined()
	}
	for _, name := range []string{"log", "info", "warn", "error"} {
		_ = console.Set(name, logFn)
	}
	_ = rt.Set("console", console)

	timeoutMS := input.Limits.TimeoutMS
	if timeoutMS <= 0 || timeoutMS > 60000 {
		timeoutMS = 60000
	}
	timer := time.AfterFunc(time.Duration(timeoutMS)*time.Millisecond, func() {
		rt.Interrupt("parser timeout")
	})
	defer timer.Stop()

	if _, err := rt.RunString(input.Code); err != nil {
		out.Error = deckAISandboxErrorText("解析器代码执行失败", err)
		out.Logs = logs.snapshot()
		return
	}
	fnVal := rt.Get("convert")
	if fnVal == nil || goja.IsUndefined(fnVal) || goja.IsNull(fnVal) {
		out.Error = "解析器没有定义 convert 函数"
		out.Logs = logs.snapshot()
		return
	}
	fn, ok := goja.AssertFunction(fnVal)
	if !ok {
		out.Error = "convert 不是函数"
		out.Logs = logs.snapshot()
		return
	}
	result, err := fn(goja.Undefined(), rt.ToValue(input.Source), rt.ToValue(input.Meta))
	if err != nil {
		out.Error = deckAISandboxErrorText("解析器执行失败", err)
		out.Logs = logs.snapshot()
		return
	}
	if _, isPromise := result.Export().(*goja.Promise); isPromise {
		out.Error = "convert 不能返回 Promise"
		out.Logs = logs.snapshot()
		return
	}

	jsonVal := rt.Get("JSON")
	if jsonVal == nil || goja.IsUndefined(jsonVal) || goja.IsNull(jsonVal) {
		out.Error = "沙箱缺少 JSON 对象"
		return
	}
	stringify, ok := goja.AssertFunction(jsonVal.ToObject(rt).Get("stringify"))
	if !ok {
		out.Error = "沙箱缺少 JSON.stringify"
		return
	}
	serialized, err := stringify(goja.Undefined(), result)
	if err != nil {
		out.Error = deckAISandboxErrorText("返回值无法序列化", err)
		out.Logs = logs.snapshot()
		return
	}
	text := serialized.String()
	if text == "" || text == "undefined" {
		out.Error = "convert 没有返回对象"
		out.Logs = logs.snapshot()
		return
	}
	maxOutput := input.Limits.MaxOutputBytes
	if maxOutput <= 0 {
		maxOutput = deckAISandboxMaxOutput
	}
	if len(text) > maxOutput {
		out.Error = fmt.Sprintf("解析器输出超过 %d 字节", maxOutput)
		out.Logs = logs.snapshot()
		return
	}
	var deck map[string]any
	if err := json.Unmarshal([]byte(text), &deck); err != nil {
		out.Error = "convert 返回值不是 JSON 对象"
		out.Logs = logs.snapshot()
		return
	}
	out.OK = true
	out.Deck = deck
	out.Logs = logs.snapshot()
	return
}

func deckAISandboxErrorText(prefix string, err error) string {
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		return "解析器执行超时"
	}
	return prefix + ": " + deckAITruncate(err.Error(), 4096)
}

type deckAISandboxLogs struct {
	lines []string
	bytes int
}

func (l *deckAISandboxLogs) add(line string) {
	if len(l.lines) >= deckAISandboxMaxLogLines || l.bytes >= deckAISandboxMaxLogBytes {
		return
	}
	if len(line) > 4096 {
		line = deckAITruncate(line, 4096)
	}
	l.bytes += len(line)
	l.lines = append(l.lines, line)
}

func (l *deckAISandboxLogs) snapshot() []string {
	if len(l.lines) == 0 {
		return nil
	}
	return append([]string(nil), l.lines...)
}

func writeDeckAISandboxResult(stdout io.Writer, out *DeckAISandboxOutput) {
	if out == nil {
		out = &DeckAISandboxOutput{Error: "解析器没有返回结果"}
	}
	_ = json.NewEncoder(stdout).Encode(out)
}
