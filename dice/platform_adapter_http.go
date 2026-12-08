package dice

import (
	"fmt"
	"path/filepath"
	"sync"

	"Scardice-core/message"
	"Scardice-core/utils"
)

type HTTPSimpleMessage struct {
	UID         string `json:"uid"`
	Message     string `json:"message"`
	MessageType string `json:"messageType"`
}

type PlatformAdapterHTTP struct {
	EndPoint      *EndPointInfo
	recentMu      sync.Mutex
	RecentMessage []HTTPSimpleMessage
}

func (pa *PlatformAdapterHTTP) appendRecentMessages(items ...HTTPSimpleMessage) {
	pa.recentMu.Lock()
	pa.RecentMessage = append(pa.RecentMessage, items...)
	pa.recentMu.Unlock()
}

// DrainRecentMessages 取走当前待展示消息并清空缓冲。
func (pa *PlatformAdapterHTTP) DrainRecentMessages() []HTTPSimpleMessage {
	pa.recentMu.Lock()
	defer pa.recentMu.Unlock()
	items := pa.RecentMessage
	pa.RecentMessage = []HTTPSimpleMessage{}
	if items == nil {
		items = []HTTPSimpleMessage{}
	}
	return items
}

func (pa *PlatformAdapterHTTP) SendSegmentToGroup(ctx *MsgContext, groupID string, msg []message.IMessageElement, flag string) {
}

func (pa *PlatformAdapterHTTP) SendSegmentToPerson(ctx *MsgContext, userID string, msg []message.IMessageElement, flag string) {
}

func (pa *PlatformAdapterHTTP) GetGroupInfoAsync(_ string) {}

func (pa *PlatformAdapterHTTP) Serve() int {
	return 0
}

func (pa *PlatformAdapterHTTP) DoRelogin() bool {
	return false
}

func (pa *PlatformAdapterHTTP) SetEnable(_ bool) {}

// messageSplitLen 返回当前指令测试请求的分段长度；未指定时沿用 300。
func (pa *PlatformAdapterHTTP) messageSplitLen(ctx *MsgContext) int {
	if ctx != nil && ctx.messageSplitLen != nil {
		n := *ctx.messageSplitLen
		if n < 0 {
			return 0
		}
		return n
	}
	return 300
}

func (pa *PlatformAdapterHTTP) SendToPerson(ctx *MsgContext, uid string, text string, flag string) {
	sp := utils.SplitLongText(text, pa.messageSplitLen(ctx), utils.DefaultSplitPaginationHint)
	items := make([]HTTPSimpleMessage, 0, len(sp))
	for _, sub := range sp {
		items = append(items, HTTPSimpleMessage{uid, sub, "private"})
	}
	pa.appendRecentMessages(items...)
	pa.EndPoint.Session.OnMessageSend(ctx, &Message{
		MessageType: "private",
		Platform:    "UI",
		Message:     text,
		Sender: SenderBase{
			UserID:   pa.EndPoint.UserID,
			Nickname: pa.EndPoint.Nickname,
		},
	}, flag)
}

func (pa *PlatformAdapterHTTP) SendToGroup(ctx *MsgContext, uid string, text string, flag string) {
	sp := utils.SplitLongText(text, pa.messageSplitLen(ctx), utils.DefaultSplitPaginationHint)
	items := make([]HTTPSimpleMessage, 0, len(sp))
	for _, sub := range sp {
		items = append(items, HTTPSimpleMessage{uid, sub, "group"})
	}
	pa.appendRecentMessages(items...)
	pa.EndPoint.Session.OnMessageSend(ctx, &Message{
		MessageType: "group",
		Platform:    "UI",
		Message:     text,
		GroupID:     "UI-Group:2001",
		Sender: SenderBase{
			UserID:   pa.EndPoint.UserID,
			Nickname: pa.EndPoint.Nickname,
		},
	}, flag)
}

func (pa *PlatformAdapterHTTP) SendFileToPerson(ctx *MsgContext, uid string, path string, flag string) {
	pa.SendToPerson(ctx, uid, fmt.Sprintf("[尝试发送文件: %s，但不支持]", filepath.Base(path)), flag)
}

func (pa *PlatformAdapterHTTP) SendFileToGroup(ctx *MsgContext, uid string, path string, flag string) {
	pa.SendToGroup(ctx, uid, fmt.Sprintf("[尝试发送文件: %s，但不支持]", filepath.Base(path)), flag)
}

func (pa *PlatformAdapterHTTP) QuitGroup(_ *MsgContext, _ string) {}

func (pa *PlatformAdapterHTTP) SetGroupCardName(_ *MsgContext, _ string) {}

func (pa *PlatformAdapterHTTP) MemberBan(_ string, _ string, _ int64) {}

func (pa *PlatformAdapterHTTP) MemberKick(_ string, _ string) {}

func (pa *PlatformAdapterHTTP) EditMessage(_ *MsgContext, _, _ string) {}

func (pa *PlatformAdapterHTTP) RecallMessage(_ *MsgContext, _ string) {}
