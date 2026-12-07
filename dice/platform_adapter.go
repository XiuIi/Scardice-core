package dice

import "Scardice-core/message"

type PlatformAdapter interface {
	Serve() int
	DoRelogin() bool
	SetEnable(enable bool)
	QuitGroup(ctx *MsgContext, ID string)

	SendToPerson(ctx *MsgContext, userID string, text string, flag string)
	SendToGroup(ctx *MsgContext, groupID string, text string, flag string)
	SetGroupCardName(ctx *MsgContext, name string)

	SendSegmentToGroup(ctx *MsgContext, groupID string, msg []message.IMessageElement, flag string)
	SendSegmentToPerson(ctx *MsgContext, userID string, msg []message.IMessageElement, flag string)

	SendFileToPerson(ctx *MsgContext, userID string, path string, flag string)
	SendFileToGroup(ctx *MsgContext, groupID string, path string, flag string)

	MemberBan(groupID string, userID string, duration int64)
	MemberKick(groupID string, userID string)

	GetGroupInfoAsync(groupID string)

	// DeleteFriend 删除好友，目前只有 QQ 平台下的 gocq 和 walleq 实现有这个方法
	// DeleteFriend(ctx *MsgContext, id string)

	// EditMessage replace the content of the message with msgID with message.
	// Context is retrieved from ctx.
	EditMessage(ctx *MsgContext, msgID, message string)
	// RecallMessage recalls the message with msgID. Context is retrieved from ctx.
	RecallMessage(ctx *MsgContext, msgID string)
}

// GroupQuitResultAdapter 是可选接口：能返回退群错误，供 WebUI 判断真实结果。
// 未实现该接口的适配器只能按“已发出请求”处理。
type GroupQuitResultAdapter interface {
	QuitGroupWithResult(ctx *MsgContext, id string) error
}

// AdapterSupportsQuitGroup 判断协议端是否真正实现了退群。
// QuitGroup 是 void 接口，未实现的适配器只能空操作或打日志；调用方必须先过滤，
// 否则会出现“后台返回成功、实际没有退群”。
func AdapterSupportsQuitGroup(ep *EndPointInfo) bool {
	if ep == nil || ep.Adapter == nil {
		return false
	}
	switch ep.Adapter.(type) {
	case *PlatformAdapterHTTP,
		*PlatformAdapterMinecraft,
		*PlatformAdapterSealChat,
		*PlatformAdapterOfficialQQ,
		*PlatformAdapterSatori,
		*PlatformAdapterSlack,
		*PlatformAdapterDingTalk,
		*PlatformAdapterRed:
		return false
	}
	return true
}

// 实现检查
var (
	_ PlatformAdapter = (*PlatformAdapterGocq)(nil)
	_ PlatformAdapter = (*PlatformAdapterDiscord)(nil)
	_ PlatformAdapter = (*PlatformAdapterDingTalk)(nil)
	_ PlatformAdapter = (*PlatformAdapterDodo)(nil)
	_ PlatformAdapter = (*PlatformAdapterHTTP)(nil)
	_ PlatformAdapter = (*PlatformAdapterKook)(nil)
	_ PlatformAdapter = (*PlatformAdapterMinecraft)(nil)
	_ PlatformAdapter = (*PlatformAdapterOfficialQQ)(nil)
	_ PlatformAdapter = (*PlatformAdapterRed)(nil)
	_ PlatformAdapter = (*PlatformAdapterSealChat)(nil)
	_ PlatformAdapter = (*PlatformAdapterSlack)(nil)
	_ PlatformAdapter = (*PlatformAdapterTelegram)(nil)
	_ PlatformAdapter = (*PlatformAdapterWalleQ)(nil)
	_ PlatformAdapter = (*PlatformAdapterSatori)(nil)
	_ PlatformAdapter = (*PlatformAdapterMilky)(nil)
	_ PlatformAdapter = (*PlatformAdapterOnebot)(nil)

	// _ PlatformAdapter = (*PlatformAdapterLagrangeGo)(nil)
)
