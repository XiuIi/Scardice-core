package dice

import (
	"strings"
	"testing"
	"time"

	"go.uber.org/zap/zaptest"
)

func newOutputStyleTestDice(t *testing.T) *Dice {
	t.Helper()
	return &Dice{Logger: zaptest.NewLogger(t).Sugar()}
}

func TestOutputStyleRedactSecrets(t *testing.T) {
	text := `token=abc123 密码：123456 sk-abcdefghijklmnop Bearer abc.def.ghijkl password: "hunter2" 正常文本`
	got := redactOutputSecrets(text, nil)

	for _, secret := range []string{"abc123", "123456", "sk-abcdefghijklmnop", "abc.def.ghijkl", "hunter2"} {
		if strings.Contains(got, secret) {
			t.Fatalf("敏感信息未隐藏: %q in %q", secret, got)
		}
	}
	for _, want := range []string{"token=[已隐藏]", "密码：[已隐藏]", "sk-[已隐藏]", "Bearer [已隐藏]", `password: "[已隐藏]"`, "正常文本"} {
		if !strings.Contains(got, want) {
			t.Fatalf("缺少期望内容 %q，实际为 %q", want, got)
		}
	}
}

func TestOutputStyleRedactSecretsQuotedAndAliases(t *testing.T) {
	cases := map[string]string{
		`password: "correct horse battery"`:      `password: "[已隐藏]"`,
		`密码："我的 秘密口令"`:                           `密码："[已隐藏]"`,
		`aws_secret_access_key = AKIA1234567890`: `aws_secret_access_key = [已隐藏]`,
		`access_key_id=AKIA1234567890`:           `access_key_id=[已隐藏]`,
		`client_secret: sk-abcdefghijklmnop`:     `client_secret: [已隐藏]`,
		`token=abc123 正常文本`:                      `token=[已隐藏] 正常文本`,
	}
	for input, want := range cases {
		got := redactOutputSecrets(input, nil)
		if got != want {
			t.Fatalf("redactOutputSecrets(%q) = %q, want %q", input, got, want)
		}
		for _, secret := range []string{"correct horse battery", "我的 秘密口令", "AKIA1234567890"} {
			if strings.Contains(got, secret) && strings.Contains(input, secret) {
				t.Fatalf("敏感值未隐藏: %q in %q", secret, got)
			}
		}
	}
}

func TestOutputStyleStripEmojiKeepsDecorations(t *testing.T) {
	got := outputStyleEmojiRe.ReplaceAllString("😀🎲❤️★☆🇨🇳1️⃣", "")
	if got != "★☆" {
		t.Fatalf("表情清理结果不符合预期: %q", got)
	}
}

func TestOutputStyleApplyOrder(t *testing.T) {
	d := newOutputStyleTestDice(t)
	d.SetOutputStyleConfig(OutputStyleConfig{
		Enable:        true,
		StripEmoji:    true,
		ReplySuffix:   " ——余烬",
		RedactSecrets: true,
	})

	got, hits := d.PreviewOutputStyle("token=abc123 😀")
	if got != "token=[已隐藏] ——余烬" {
		t.Fatalf("改写结果不符合预期: %q", got)
	}
	if strings.Join(hits, ",") != "redact,emoji,suffix" {
		t.Fatalf("命中顺序不符合预期: %v", hits)
	}
}

func TestOutputStyleDisabledIsNoop(t *testing.T) {
	d := newOutputStyleTestDice(t)
	d.SetOutputStyleConfig(OutputStyleConfig{
		Enable:        false,
		StripEmoji:    true,
		ReplySuffix:   " ——余烬",
		RedactSecrets: true,
	})

	got, hits := d.PreviewOutputStyle("token=abc123 😀")
	// Preview 不检查总开关，这里直接验证运行时入口。
	got, allowed := d.applyOutputStyle("UI-Group:1", true, "token=abc123 😀")
	if !allowed || got != "token=abc123 😀" || len(hits) != 3 {
		t.Fatalf("关闭时不应改写: got=%q allowed=%v previewHits=%v", got, allowed, hits)
	}
	if entries := d.GetOutputStyleAudit(); len(entries) != 0 {
		t.Fatalf("关闭时不应产生审计记录: %v", entries)
	}
}

func TestOutputStyleExtraHidden(t *testing.T) {
	d := newOutputStyleTestDice(t)
	d.SetOutputStyleConfig(OutputStyleConfig{
		Enable:        true,
		RedactSecrets: true,
		ExtraHidden:   []string{"内部口令ABC", "  ", "内部口令ABC"},
	})

	got, _ := d.PreviewOutputStyle("这是内部口令ABC，请勿外传")
	if got != "这是[已隐藏]，请勿外传" {
		t.Fatalf("额外隐藏内容未生效: %q", got)
	}
}

func TestOutputStyleAuditMasked(t *testing.T) {
	d := newOutputStyleTestDice(t)
	d.SetOutputStyleConfig(OutputStyleConfig{
		Enable:        true,
		RedactSecrets: true,
		DebugAudit:    true,
	})

	_, allowed := d.applyOutputStyle("UI-Group:1", true, "token=abcdef123456")
	if !allowed {
		t.Fatal("运行时入口不应拦截消息")
	}
	entries := d.GetOutputStyleAudit()
	if len(entries) != 1 {
		t.Fatalf("审计记录数量不符合预期: %d", len(entries))
	}
	entry := entries[0]
	if strings.Contains(entry.Preview, "abcdef123456") {
		t.Fatalf("审计预览泄露了原始凭据: %q", entry.Preview)
	}
	if entry.Preview != "token=[已隐藏]" {
		t.Fatalf("审计预览重复遮蔽或未包含隐藏标记: %q", entry.Preview)
	}
	if entry.Target != "UI-Group:1" || !entry.Group || entry.BeforeLen <= entry.AfterLen {
		t.Fatalf("审计字段不符合预期: %+v", entry)
	}
}

func TestOutputStyleSuffixNoDuplicate(t *testing.T) {
	d := newOutputStyleTestDice(t)
	d.SetOutputStyleConfig(OutputStyleConfig{
		Enable:      true,
		ReplySuffix: " ——余烬",
	})

	got, hits := d.PreviewOutputStyle("已有内容 ——余烬")
	if got != "已有内容 ——余烬" {
		t.Fatalf("后缀被重复追加: %q", got)
	}
	if len(hits) != 0 {
		t.Fatalf("不应产生命中: %v", hits)
	}
}

func TestOutputStyleAppliedToGroupReply(t *testing.T) {
	d, ep, adapter, cleanup := newExecuteNewTestDice(t)
	defer cleanup()
	d.Config.OutputStyle = OutputStyleConfig{
		Enable:        true,
		StripEmoji:    true,
		ReplySuffix:   "——余烬",
		RedactSecrets: true,
	}

	group := &GroupInfo{GroupID: "QQ-Group:10001", Players: new(SyncMap[string, *GroupPlayerInfo])}
	d.ImSession.ServiceAtNew.Store(group.GroupID, group)
	ctx := &MsgContext{
		Dice: d, EndPoint: ep, Session: d.ImSession, Group: group, MessageType: "group",
	}
	msg := newGroupMsg(group.GroupID, "QQ:20002", "test")
	ReplyGroup(ctx, msg, "token=abc123 😀")

	got, ok := adapter.waitForMsg(time.Second)
	if !ok {
		t.Fatal("未收到群消息")
	}
	if got != "token=[已隐藏] ——余烬" {
		t.Fatalf("群回复不符合预期: %q", got)
	}
}

func TestOutputStyleAppliedToPrivateReply(t *testing.T) {
	d, ep, adapter, cleanup := newExecuteNewTestDice(t)
	defer cleanup()
	d.Config.OutputStyle = OutputStyleConfig{
		Enable:        true,
		RedactSecrets: true,
	}

	ctx := &MsgContext{Dice: d, EndPoint: ep, Session: d.ImSession, MessageType: "private"}
	msg := newPrivateMsg("QQ:20002", "test")
	ReplyPerson(ctx, msg, "password=abcdef")

	got, ok := adapter.waitForMsg(time.Second)
	if !ok {
		t.Fatal("未收到私聊消息")
	}
	if got != "password=[已隐藏]" {
		t.Fatalf("私聊回复不符合预期: %q", got)
	}
}

func TestOutputStyleClearAudit(t *testing.T) {
	d := newOutputStyleTestDice(t)
	d.SetOutputStyleConfig(OutputStyleConfig{
		Enable:        true,
		RedactSecrets: true,
		DebugAudit:    true,
	})
	_, _ = d.applyOutputStyle("UI:2", false, "password=abcdef")
	if len(d.GetOutputStyleAudit()) != 1 {
		t.Fatal("应产生一条审计记录")
	}
	d.ClearOutputStyleAudit()
	if len(d.GetOutputStyleAudit()) != 0 {
		t.Fatal("审计记录未清空")
	}
}
