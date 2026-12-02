package dice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	milky "github.com/Szzrain/Milky-go-sdk"
	"go.uber.org/zap"

	"Scardice-core/dice/events"
	"Scardice-core/logger"
	"Scardice-core/message"
	"Scardice-core/utils/procs"
)

type PlatformAdapterMilky struct {
	EndPoint            *EndPointInfo  `json:"-"                     yaml:"-"`
	intentSession       *milky.Session `json:"-"                     yaml:"-"`
	WsGateway           string         `json:"ws_gateway"            yaml:"ws_gateway"`
	RestGateway         string         `json:"rest_gateway"          yaml:"rest_gateway"`
	Token               string         `json:"-"                     yaml:"token"`
	IgnoreFriendRequest bool           `json:"ignore_friend_request" yaml:"ignore_friend_request"`
	// 内置
	// BuiltInMode 留空则视为分离，目前支持的字段为 lagrangeV2
	BuiltInMode       string          `json:"built_in_mode" yaml:"built_in_mode"`
	MilkyProcess      *procs.Process  `json:"-" yaml:"-"`
	BuiltInLoginState MilkyLoginState `json:"loginState" yaml:"-"`
	QrCodeData        []byte          `json:"-"                          yaml:"-"`
	milkyRebootTimes  int             `json:"-" yaml:"-"` // 内置进程异常退出后的自动重启次数

	milkyMu           sync.Mutex
	milkySessionToken uint64
	serveMu           sync.Mutex
	serveRunning      bool
}

func (pa *PlatformAdapterMilky) milkySession() *milky.Session {
	if pa == nil {
		return nil
	}
	pa.milkyMu.Lock()
	defer pa.milkyMu.Unlock()
	return pa.intentSession
}

func (pa *PlatformAdapterMilky) replaceMilkySession(s *milky.Session) uint64 {
	pa.milkyMu.Lock()
	defer pa.milkyMu.Unlock()
	pa.intentSession = s
	pa.milkySessionToken++
	return pa.milkySessionToken
}

func (pa *PlatformAdapterMilky) milkySessionTokenIs(token uint64) bool {
	if pa == nil {
		return false
	}
	pa.milkyMu.Lock()
	defer pa.milkyMu.Unlock()
	return token != 0 && pa.milkySessionToken == token
}

// clearMilkySession 仅当 token 仍是当前值时才清空，避免旧会话退出时误清新会话。
func (pa *PlatformAdapterMilky) clearMilkySession(token uint64) *milky.Session {
	pa.milkyMu.Lock()
	defer pa.milkyMu.Unlock()
	if token != 0 && pa.milkySessionToken != token {
		return nil
	}
	old := pa.intentSession
	pa.intentSession = nil
	return old
}

type MilkyLoginState int64

const (
	MilkyLoginStateInit MilkyLoginState = iota
	MilkyLoginStatePlaceholder
	MilkyLoginStateQRWaitingForScan
	MilkyLoginStateConnecting
	MilkyLoginStateQRConnected
	MilkyLoginStateFailed
	MilkyLoginStateQRWaitingForConfirm MilkyLoginState = 8
	MilkyLoginStateCancelled           MilkyLoginState = 9
	MilkyLoginStateCodeExpired         MilkyLoginState = 12
)

func (pa *PlatformAdapterMilky) SendSegmentToGroup(ctx *MsgContext, groupID string, msg []message.IMessageElement, flag string) {
	log := zap.S().Named(logger.LogKeyAdapter)
	id, err := strconv.ParseInt(ExtractQQGroupID(groupID), 10, 64)
	if err != nil {
		log.Errorf("Invalid group ID %s: %v", groupID, err)
		return
	}
	elements := ParseMessageToMilky(msg)
	if len(elements) == 0 {
		log.Warnf("Skipping Milky group message to %s: no supported message elements", groupID)
		return
	}
	ret, err := func() (*milky.MessageRet, error) {
		session := pa.milkySession()
		if session == nil {
			return nil, errors.New("milky session unavailable")
		}
		return session.SendGroupMessage(id, &elements)
	}()
	if err != nil {
		log.Errorf("Failed to send group message to %s: %v", groupID, err)
		return
	}
	pa.EndPoint.Session.OnMessageSend(ctx, &Message{
		Platform:    "QQ",
		MessageType: "group",
		Segment:     msg,
		GroupID:     groupID,
		Sender: SenderBase{
			UserID:   pa.EndPoint.UserID,
			Nickname: pa.EndPoint.Nickname,
		},
		RawID: ret.MessageSeq,
	}, flag)
}

func (pa *PlatformAdapterMilky) SendSegmentToPerson(ctx *MsgContext, userID string, msg []message.IMessageElement, flag string) {
	log := zap.S().Named(logger.LogKeyAdapter)
	id, err := strconv.ParseInt(ExtractQQUserID(userID), 10, 64)
	if err != nil {
		log.Errorf("Invalid user ID %s: %v", userID, err)
		return
	}
	elements := ParseMessageToMilky(msg)
	if len(elements) == 0 {
		log.Warnf("Skipping Milky private message to %s: no supported message elements", userID)
		return
	}
	ret, err := func() (*milky.MessageRet, error) {
		session := pa.milkySession()
		if session == nil {
			return nil, errors.New("milky session unavailable")
		}
		return session.SendPrivateMessage(id, &elements)
	}()
	if err != nil {
		log.Errorf("Failed to send private message to %s: %v", userID, err)
		return
	}
	pa.EndPoint.Session.OnMessageSend(ctx, &Message{
		Platform:    "QQ",
		MessageType: "private",
		Segment:     msg,
		Sender: SenderBase{
			UserID:   pa.EndPoint.UserID,
			Nickname: pa.EndPoint.Nickname,
		},
		RawID: ret.MessageSeq,
	}, flag)
}

func (pa *PlatformAdapterMilky) GetGroupInfoAsync(groupID string) {
	log := zap.S().Named(logger.LogKeyAdapter)
	id, err := strconv.ParseInt(ExtractQQGroupID(groupID), 10, 64)
	if err != nil {
		log.Errorf("Invalid group ID %s: %v", groupID, err)
		return
	}
	session := pa.milkySession()
	if session == nil {
		log.Warnf("Milky 未连接，跳过获取群信息: %s", groupID)
		return
	}
	groupInfoMilky, err := session.GetGroupInfo(id, true)
	if err != nil {
		log.Errorf("Failed to get group info for %s: %v", groupID, err)
		return
	}
	if groupInfoMilky == nil {
		log.Warnf("Group info for %s is nil", groupID)
		return
	}
	dm := pa.EndPoint.Session.Parent.Parent
	dm.GroupNameCache.Store(groupID, &GroupNameCacheItem{
		Name: groupInfoMilky.Name,
		time: time.Now().Unix(),
	})
	imSession := pa.EndPoint.Session
	groupInfo, ok := imSession.ServiceAtNew.Load(groupID)
	if ok {
		if groupInfoMilky.Name != groupInfo.GroupName {
			// 更新群名
			groupInfo.GroupName = groupInfoMilky.Name
			groupInfo.MarkDirty(imSession.Parent)
		}
	}
}

// recoverMilkyEvent 捕获 Milky SDK 回调中的 panic，避免单个异常事件带走进程。
func recoverMilkyEvent(log *zap.SugaredLogger, name string) {
	if r := recover(); r != nil {
		log.Errorf("Milky %s 处理器异常: %v\n%s", name, r, debug.Stack())
	}
}

// convertReceiveMessage 将 Milky 消息转换为内部 Message。
// 临时会话/空消息返回 (nil, nil)；缺少群或好友信息等异常返回 error。
func (pa *PlatformAdapterMilky) convertReceiveMessage(m *milky.ReceiveMessage) (*Message, error) {
	if m == nil {
		return nil, errors.New("nil milky message")
	}
	log := zap.S().Named(logger.LogKeyAdapter)
	msg := &Message{
		Platform: "QQ",
		Time:     m.Time,
		RawID:    m.MessageSeq,
		Sender: SenderBase{
			UserID:  FormatDiceIDQQ(strconv.FormatInt(m.SenderId, 10)),
			IsRobot: isQQBotUIN(m.SenderId),
		},
	}
	switch m.MessageScene {
	case "group":
		if m.Group == nil || m.GroupMember == nil {
			return nil, fmt.Errorf("group message without group info: %v", m)
		}
		msg.GroupID = FormatDiceIDQQGroup(strconv.FormatInt(m.Group.GroupId, 10))
		msg.MessageType = "group"
		msg.GroupName = m.Group.Name
		msg.Sender.GroupRole = m.GroupMember.Role
		msg.Sender.Nickname = m.GroupMember.Nickname
	case "friend":
		if m.Friend == nil {
			return nil, fmt.Errorf("friend message without friend info: %v", m)
		}
		msg.MessageType = "private"
		msg.Sender.Nickname = m.Friend.Nickname
	default:
		return nil, nil // 临时对话消息，不处理
	}
	for _, segment := range m.Segments {
		switch seg := segment.(type) {
		case *milky.TextElement:
			log.Debugf(" Text: %s", seg.Text)
			msg.Segment = append(msg.Segment, &message.TextElement{
				Content: seg.Text,
			})
		case *milky.ImageElement:
			log.Debugf(" Image: %s", seg.TempURL)
			msg.Segment = append(msg.Segment, &message.ImageElement{
				URL: seg.TempURL,
			})
		case *milky.AtElement:
			log.Debugf(" At: %d", seg.UserID)
			msg.Segment = append(msg.Segment, &message.AtElement{
				Target:  strconv.FormatInt(seg.UserID, 10),
				IsRobot: isQQBotUIN(seg.UserID),
			})
		case *milky.ReplyElement:
			log.Debugf(" Reply to message ID: %d", seg.MessageSeq)
			msg.Segment = append(msg.Segment, &message.ReplyElement{
				ReplySeq: strconv.FormatInt(seg.MessageSeq, 10),
			})
		case *milky.ForwardElement:
			forward := pa.loadMilkyForward(seg.ForwardID, 0)
			msg.Segment = append(msg.Segment, forward)
		default:
			log.Debugf("Unknown segment type: %T", segment)
		}
	}
	if len(msg.Segment) == 0 {
		return nil, nil // 如果没有消息内容，忽略
	}
	return msg, nil
}

func (pa *PlatformAdapterMilky) Serve() int {
	log := zap.S().Named(logger.LogKeyAdapter)

	restGateway := strings.TrimSpace(pa.RestGateway)
	wsGateway := strings.TrimSpace(pa.WsGateway)
	if restGateway == "" || wsGateway == "" {
		log.Error("Milky 连接地址为空，已拒绝连接")
		if pa.EndPoint != nil {
			pa.EndPoint.State = 3
		}
		return 1
	}
	pa.RestGateway = strings.TrimRight(restGateway, "/")
	pa.WsGateway = strings.TrimRight(wsGateway, "/")
	pa.EndPoint.State = 2 // 设置状态为连接中

	session, err := milky.New(pa.WsGateway, pa.RestGateway, pa.Token, log.Named(logger.LogKeyAdapter))
	if err != nil {
		log.Errorf("Milky SDK initialization failed: %v", err)
		return 1
	}
	oldSession := pa.milkySession()
	token := pa.replaceMilkySession(session)
	if oldSession != nil && oldSession != session {
		_ = oldSession.CloseManually()
	}
	d := pa.EndPoint.Session.Parent
	saveState := func() {
		d.LastUpdatedTime = time.Now().Unix()
		d.Save(false)
	}
	session.OnDisconnect = func(err error) {
		if !pa.milkySessionTokenIs(token) {
			return
		}
		pa.EndPoint.State = StateConnecting
		if err != nil {
			setEndpointLastError(pa.EndPoint, err.Error())
		}
		saveState()
	}
	session.OnReconnect = func() {
		if !pa.milkySessionTokenIs(token) {
			return
		}
		pa.EndPoint.State = StateConnected
		setEndpointLastError(pa.EndPoint, "")
		saveState()
	}
	session.OnReconnectFailed = func(err error) {
		if !pa.milkySessionTokenIs(token) {
			return
		}
		pa.EndPoint.State = StateConnecting
		if err != nil {
			setEndpointLastError(pa.EndPoint, err.Error())
		}
		saveState()
	}
	session.AddHandler(func(session2 *milky.Session, m *milky.ReceiveMessage) {
		defer recoverMilkyEvent(log, "message")
		if m == nil {
			return
		}
		log.Debugf("Received message: Sender %d", m.SenderId)
		if pa.EndPoint != nil && FormatDiceIDQQ(strconv.FormatInt(m.SenderId, 10)) == pa.EndPoint.UserID {
			log.Debugf("Ignoring self message: %v", m)
			return // 忽略自己的消息
		}
		msg, err := pa.convertReceiveMessage(m)
		if err != nil {
			log.Warnf("Received Milky message that cannot be handled: %v", err)
			return
		}
		if msg == nil {
			return
		}
		pa.EndPoint.Session.ExecuteNew(pa.EndPoint, msg)
	})
	session.AddHandler(func(session2 *milky.Session, m *milky.GroupNudge) {
		defer recoverMilkyEvent(log, "group_nudge")
		if m == nil {
			return
		}
		log.Debugf("Received group nudge: Group %d, Sender %d", m.GroupID, m.SenderID)
		msg := &Message{
			Platform:    "QQ",
			GroupID:     FormatDiceIDQQGroup(strconv.FormatInt(m.GroupID, 10)),
			MessageType: "group",
			Sender: SenderBase{
				UserID: FormatDiceIDQQ(strconv.FormatInt(m.SenderID, 10)),
			},
		}
		pa.EndPoint.Session.OnPoke(CreateTempCtx(pa.EndPoint, msg), &events.PokeEvent{
			GroupID:   msg.GroupID,
			SenderID:  msg.Sender.UserID,
			TargetID:  FormatDiceIDQQ(strconv.FormatInt(m.ReceiverID, 10)),
			IsPrivate: false,
		})
	})
	session.AddHandler(func(session2 *milky.Session, m *milky.FriendNudge) {
		defer recoverMilkyEvent(log, "friend_nudge")
		if m == nil {
			return
		}
		log.Debugf("Received friend nudge: Sender %d", m.UserID)
		msg := &Message{
			Platform:    "QQ",
			MessageType: "private",
			Sender: SenderBase{
				UserID: FormatDiceIDQQ(strconv.FormatInt(m.UserID, 10)),
			},
		}
		event := &events.PokeEvent{
			SenderID:  msg.Sender.UserID,
			IsPrivate: true,
		}
		if m.IsSelfReceive {
			event.TargetID = pa.EndPoint.UserID
		} else {
			event.TargetID = msg.Sender.UserID
		}
		pa.EndPoint.Session.OnPoke(CreateTempCtx(pa.EndPoint, msg), event)
	})
	session.AddHandler(func(session2 *milky.Session, m *milky.GroupMemberDecrease) {
		defer recoverMilkyEvent(log, "group_member_decrease")
		if m == nil {
			return
		}
		log.Debugf("Group member decrease: Group %d, User %d, Operator %d", m.GroupID, m.UserID, m.OperatorID)
		msg := &Message{
			Platform:    "QQ",
			GroupID:     FormatDiceIDQQGroup(strconv.FormatInt(m.GroupID, 10)),
			MessageType: "group",
			Sender: SenderBase{
				UserID: FormatDiceIDQQ(strconv.FormatInt(m.OperatorID, 10)),
			},
		}
		if FormatDiceIDQQ(strconv.FormatInt(m.UserID, 10)) == pa.EndPoint.UserID {
			log.Infof("Bot has left group %s", msg.GroupID)
			if m.OperatorID == 0 {
				log.Debugf("Bot left group %s without an operator ID, treating as a normal leave", msg.GroupID)
				pa.EndPoint.Session.OnGroupLeave(CreateTempCtx(pa.EndPoint, msg), &events.GroupLeaveEvent{
					GroupID:    msg.GroupID,
					UserID:     pa.EndPoint.UserID,
					OperatorID: "",
				})
			} else {
				log.Debugf("Bot left group %s with operator ID %d", msg.GroupID, m.OperatorID)
				pa.EndPoint.Session.OnGroupLeave(CreateTempCtx(pa.EndPoint, msg), &events.GroupLeaveEvent{
					GroupID:    msg.GroupID,
					UserID:     pa.EndPoint.UserID,
					OperatorID: FormatDiceIDQQ(strconv.FormatInt(m.OperatorID, 10)),
				})
			}
		}
	})
	session.AddHandler(func(session2 *milky.Session, m *milky.GroupMemberIncrease) {
		defer recoverMilkyEvent(log, "group_member_increase")
		if m == nil {
			return
		}
		ctx := &MsgContext{MessageType: "group", EndPoint: pa.EndPoint, Session: pa.EndPoint.Session, Dice: pa.EndPoint.Session.Parent}
		inviterID := FormatDiceIDQQ(strconv.FormatInt(m.InvitorID, 10))
		msg := &Message{
			Time:        time.Now().Unix(),
			MessageType: "group",
			GroupID:     "QQ-Group:" + strconv.FormatInt(m.GroupID, 10),
			Platform:    "QQ",
			Sender: SenderBase{
				UserID: inviterID,
			},
		}
		newMemberUID := FormatDiceIDQQ(strconv.FormatInt(m.UserID, 10))
		// 自己加群
		if newMemberUID == pa.EndPoint.UserID {
			pa.EndPoint.Session.OnGroupJoined(ctx, msg)
		} else {
			// 其他人被邀请加群
			msg.Sender.UserID = newMemberUID
			pa.EndPoint.Session.OnGroupMemberJoined(ctx, msg)
		}
	})
	session.AddHandler(func(session *milky.Session, m *milky.GroupMute) {
		defer recoverMilkyEvent(log, "group_mute")
		if m == nil {
			return
		}
		ctx := &MsgContext{MessageType: "group", EndPoint: pa.EndPoint, Session: pa.EndPoint.Session, Dice: pa.EndPoint.Session.Parent}
		dm := pa.EndPoint.Session.Parent.Parent
		groupId := FormatDiceIDQQGroup(strconv.FormatInt(m.GroupID, 10))
		if FormatDiceIDQQ(strconv.FormatInt(m.UserID, 10)) == pa.EndPoint.UserID {
			opUID := FormatDiceIDQQ(strconv.FormatInt(m.OperatorID, 10))
			groupName := dm.TryGetGroupName(groupId)
			userName := dm.TryGetUserName(opUID)

			ctx.Dice.Config.BanList.AddScoreByGroupMuted(opUID, groupId, ctx)
			txt := fmt.Sprintf("被禁言: 在群组<%s>(%s)中被禁言，时长%d秒，操作者:<%s>(%d)", groupName, groupId, m.Duration, userName, m.OperatorID)
			log.Info(txt)
			ctx.Notice(txt, NoticeTypeGroup)
		}
	})
	session.AddHandler(func(session2 *milky.Session, m *milky.FriendRequest) {
		defer recoverMilkyEvent(log, "friend_request")
		if m != nil {
			ctx := &MsgContext{MessageType: "private", EndPoint: pa.EndPoint, Session: pa.EndPoint.Session, Dice: pa.EndPoint.Session.Parent}
			pa.handelFriendRequest(ctx, m)
		}
	})
	session.AddHandler(func(session2 *milky.Session, m *milky.GroupInvitation) {
		defer recoverMilkyEvent(log, "group_invitation")
		dm := pa.EndPoint.Session.Parent.Parent
		if m == nil {
			return
		}
		ctx := &MsgContext{MessageType: "group", EndPoint: pa.EndPoint, Session: pa.EndPoint.Session, Dice: pa.EndPoint.Session.Parent}
		uid := FormatDiceIDQQ(strconv.FormatInt(m.InitiatorID, 10))
		groupId := FormatDiceIDQQGroup(strconv.FormatInt(m.GroupID, 10))
		groupName := dm.TryGetGroupName(groupId)
		userName := dm.TryGetUserName(uid)
		txt := fmt.Sprintf("收到QQ加群邀请: 群组<%s>(%s) 邀请人:<%s>(%d)", groupName, groupId, userName, m.InitiatorID)
		log.Info(txt)
		ctx.Notice(txt, NoticeTypeInvite)

		// 邀请人在黑名单上
		banInfo, ok := ctx.Dice.Config.BanList.GetByID(uid)
		if ok {
			if banInfo.Rank == BanRankBanned && ctx.Dice.Config.BanList.BanBehaviorRefuseInvite {
				pa.SetGroupAddRequest(m.GroupID, m.InvitationSeq, false)
				return
			}
		}

		// 信任模式，如果不是信任，又不是master则拒绝拉群邀请
		isMaster := ctx.Dice.IsMaster(uid)
		if ctx.Dice.Config.TrustOnlyMode && ((banInfo != nil && banInfo.Rank != BanRankTrusted) && !isMaster) {
			pa.SetGroupAddRequest(m.GroupID, m.InvitationSeq, false)
			return
		}

		// 群在黑名单上
		banInfo, ok = ctx.Dice.Config.BanList.GetByID(groupId)
		if ok {
			if banInfo.Rank == BanRankBanned {
				pa.SetGroupAddRequest(m.GroupID, m.InvitationSeq, false)
				return
			}
		}

		if ctx.Dice.Config.RefuseGroupInvite {
			pa.SetGroupAddRequest(m.GroupID, m.InvitationSeq, false)
			return
		}

		pa.SetGroupAddRequest(m.GroupID, m.InvitationSeq, true)
	})
	session.AddHandler(func(session2 *milky.Session, m *milky.MessageRecall) {
		defer recoverMilkyEvent(log, "message_recall")
		if m == nil {
			return
		}
		msg := new(Message)
		msg.Time = time.Now().Unix()
		msg.Platform = "QQ"
		msg.RawID = m.MessageSeq
		switch m.MessageScene {
		case "group":
			msg.MessageType = "group"
			msg.GroupID = FormatDiceIDQQGroup(strconv.FormatInt(m.PeerID, 10))
			msg.Sender = SenderBase{
				UserID: FormatDiceIDQQ(strconv.FormatInt(m.SenderID, 10)),
			}
		case "friend":
			msg.MessageType = "private"
			msg.Sender = SenderBase{
				UserID: FormatDiceIDQQ(strconv.FormatInt(m.SenderID, 10)),
			}
		default:
			return
		}
		mctx := &MsgContext{Session: pa.EndPoint.Session, EndPoint: pa.EndPoint, Dice: pa.EndPoint.Session.Parent, MessageType: msg.MessageType}
		pa.EndPoint.Session.OnMessageDeleted(mctx, msg)
	})
	d = pa.EndPoint.Session.Parent
	err = session.Open()
	if err != nil {
		log.Errorf("Failed to open Milky session: %v", err)
		setEndpointLastError(pa.EndPoint, err.Error())
		if old := pa.clearMilkySession(token); old != nil {
			_ = old.CloseManually()
		}
		d.LastUpdatedTime = time.Now().Unix()
		d.Save(false)
		return 1
	}
	info, err := session.GetLoginInfo()
	if err != nil {
		// 获取登录信息失败，视为连接失败
		log.Errorf("Failed to get login info: %v", err)
		setEndpointLastError(pa.EndPoint, err.Error())
		_ = session.CloseManually()
		pa.clearMilkySession(token)
		d.LastUpdatedTime = time.Now().Unix()
		d.Save(false)
		return 1
	}

	log.Infof("Milky 服务连接成功，账号<%s>(%d)", info.Nickname, info.UIN)
	pa.EndPoint.UserID = fmt.Sprintf("QQ:%d", info.UIN)
	pa.EndPoint.Nickname = info.Nickname
	pa.EndPoint.State = 1
	pa.EndPoint.Enable = true
	setEndpointLastError(pa.EndPoint, "")
	d.LastUpdatedTime = time.Now().Unix()
	d.Save(false)
	return 0
}

func (pa *PlatformAdapterMilky) convertMilkyReceivedSegments(segments []milky.IMessageElement, depth int) []message.IMessageElement {
	ret := make([]message.IMessageElement, 0, len(segments))
	for _, segment := range segments {
		switch seg := segment.(type) {
		case *milky.TextElement:
			ret = append(ret, &message.TextElement{Content: seg.Text})
		case *milky.ImageElement:
			ret = append(ret, &message.ImageElement{URL: seg.TempURL})
		case *milky.AtElement:
			ret = append(ret, &message.AtElement{Target: strconv.FormatInt(seg.UserID, 10), IsRobot: isQQBotUIN(seg.UserID)})
		case *milky.ReplyElement:
			ret = append(ret, &message.ReplyElement{ReplySeq: strconv.FormatInt(seg.MessageSeq, 10)})
		case *milky.ForwardElement:
			ret = append(ret, pa.loadMilkyForward(seg.ForwardID, depth))
		}
	}
	return ret
}

func (pa *PlatformAdapterMilky) loadMilkyForward(forwardID string, depth int) *message.ForwardElement {
	ret := &message.ForwardElement{Kind: "forward", ForwardID: forwardID}
	if depth >= maxForwardExpandDepth {
		ret.LoadError = "forward nesting limit reached"
		return ret
	}
	if pa == nil || forwardID == "" {
		ret.LoadError = "Milky session or forward ID unavailable"
		return ret
	}
	session := pa.milkySession()
	if session == nil {
		ret.LoadError = "Milky session or forward ID unavailable"
		return ret
	}
	requestCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	raw, err := session.Request("POST", milky.EndpointGetForwardedMessages, map[string]interface{}{"forward_id": forwardID}, milky.WithContext(requestCtx))
	if err != nil {
		ret.LoadError = err.Error()
		return ret
	}
	var response struct {
		Status  string `json:"status"`
		RetCode int    `json:"retcode"`
		Message string `json:"message"`
		Data    struct {
			Messages []struct {
				MessageSeq int64           `json:"message_seq"`
				SenderID   int64           `json:"sender_id"`
				UserID     int64           `json:"user_id"`
				SenderName string          `json:"sender_name"`
				AvatarURL  string          `json:"avatar_url"`
				Time       int64           `json:"time"`
				Segments   json.RawMessage `json:"segments"`
			} `json:"messages"`
		} `json:"data"`
	}
	if err = json.Unmarshal(raw, &response); err != nil {
		ret.LoadError = err.Error()
		return ret
	}
	if response.RetCode != 0 || response.Status != "ok" {
		ret.LoadError = response.Message
		return ret
	}
	for index, node := range response.Data.Messages {
		if index >= maxForwardNodeCount {
			break
		}
		senderID := node.SenderID
		if senderID == 0 {
			senderID = node.UserID
		}
		segments, parseErr := milky.UnmarshalIMessageElements(node.Segments)
		if parseErr != nil {
			ret.LoadError = parseErr.Error()
			continue
		}
		ret.Nodes = append(ret.Nodes, message.ForwardNode{
			MessageID: strconv.FormatInt(node.MessageSeq, 10), SenderID: strconv.FormatInt(senderID, 10),
			SenderName: node.SenderName, AvatarURL: node.AvatarURL, Time: node.Time,
			Elements: pa.convertMilkyReceivedSegments(segments, depth+1),
		})
	}
	ret.Loaded = true
	return ret
}

func (pa *PlatformAdapterMilky) SetGroupAddRequest(groupId int64, invitationSeq int64, approve bool) {
	log := zap.S().Named(logger.LogKeyAdapter)
	session := pa.milkySession()
	if session == nil {
		log.Warn("Milky 未连接，跳过处理群邀请")
		return
	}
	if approve {
		err := session.AcceptGroupInvitation(groupId, invitationSeq)
		if err != nil {
			log.Errorf("Failed to accept group invitation: %v", err)
			return
		}
	} else {
		// 拒绝加群邀请
		err := session.RejectGroupInvitation(groupId, invitationSeq)
		if err != nil {
			log.Errorf("Failed to refuse group invitation: %v", err)
			return
		}
	}
}

func (pa *PlatformAdapterMilky) handelFriendRequest(ctx *MsgContext, event *milky.FriendRequest) {
	log := zap.S().Named(logger.LogKeyAdapter)
	var comment string
	if event.Comment != "" {
		comment = normalizeMilkyFriendRequestComment(event.Comment)
	}

	toMatch := strings.TrimSpace(pa.EndPoint.Session.Parent.Config.FriendAddComment)
	willAccept := comment == DiceFormat(ctx, toMatch)
	if toMatch == "" {
		willAccept = true
	}

	if !willAccept {
		willAccept = checkMilkyFriendAddVerify(comment, toMatch)
	}

	if comment == "" {
		comment = "(无)"
	} else {
		comment = formatMilkyFriendRequestCommentForLog(comment)
	}

	// 检查黑名单
	extra := ""
	uid := FormatDiceIDQQ(strconv.FormatInt(event.InitiatorID, 10))
	banInfo, ok := ctx.Dice.Config.BanList.GetByID(uid)
	if ok {
		if banInfo.Rank == BanRankBanned && ctx.Dice.Config.BanList.BanBehaviorRefuseInvite {
			if willAccept {
				extra = "。回答正确，但为被禁止用户，准备自动拒绝"
			} else {
				extra = "。回答错误，且为被禁止用户，准备自动拒绝"
			}
			willAccept = false
		}
	}

	if pa.IgnoreFriendRequest {
		extra += "。由于设置了忽略邀请，此信息仅为通报"
	}

	txt := fmt.Sprintf("收到QQ好友邀请: 邀请人:%s, 验证信息: %s, 是否自动同意: %t%s", strconv.FormatInt(event.InitiatorID, 10), comment, willAccept, extra)
	log.Info(txt)
	ctx.Notice(txt, NoticeTypeInvite)

	// 忽略邀请
	if pa.IgnoreFriendRequest {
		return
	}

	time.Sleep(time.Duration((0.8 + rand.Float64()) * float64(time.Second)))

	if willAccept {
		pa.SetFriendAddRequest(event.InitiatorUID, true, "")
	} else {
		pa.SetFriendAddRequest(event.InitiatorUID, false, "验证信息不符")
	}
	sendSpeech := func() {
		defer func() {
			if r := recover(); r != nil {
				log.Errorf("好友致辞异常: %v 堆栈: %v", r, string(debug.Stack()))
			}
		}()

		// 稍作等待后发好友致辞
		time.Sleep(2 * time.Second)
		selfId, err := strconv.ParseInt(ExtractQQUserID(pa.EndPoint.UserID), 10, 64)
		if err != nil {
			log.Errorf("好友致辞异常: 无法解析自己的QQ号: %v", err)
			return
		}
		event.InitiatorID = selfId
		msg := &Message{
			MessageType: "private",
			Platform:    "QQ",
			Sender: SenderBase{
				UserID: uid,
			},
		}
		ctx.Group, ctx.Player = GetPlayerInfoBySender(ctx, msg)

		welcome := DiceFormatTmpl(ctx, "核心:骰子成为好友")
		log.Infof("与 %s 成为好友，发送好友致辞: %s", uid, welcome)

		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Errorf("好友致辞异常: %v 堆栈: %v", r, string(debug.Stack()))
				}
			}()

			ReplyPerson(ctx, msg, welcome)
			if groupInfo, ok := ctx.Session.ServiceAtNew.Load(ctx.Group.GroupID); ok {
				groupInfo.TriggerExtHook(ctx.Dice, func(ext *ExtInfo) func() {
					if ext.OnBecomeFriend == nil {
						return nil
					}
					return func() { ext.OnBecomeFriend(ctx, msg) }
				})
			}
		}()
	}
	if willAccept {
		sendSpeech()
	}
}

var milkyFriendRequestAnswerPattern = regexp.MustCompile(`\n回答:([^\n]+)`)
var milkyFriendRequestExpectedItemPattern = regexp.MustCompile(`\s+`)

func normalizeMilkyFriendRequestComment(comment string) string {
	comment = strings.TrimSpace(comment)
	comment = strings.ReplaceAll(comment, "\u00a0", " ")
	comment = strings.ReplaceAll(comment, "\r\n", "\n")
	comment = strings.ReplaceAll(comment, `\r\n`, "\n")
	comment = strings.ReplaceAll(comment, `\n`, "\n")
	return comment
}

func formatMilkyFriendRequestCommentForLog(comment string) string {
	comment = strings.ReplaceAll(comment, `\`, `\\`)
	comment = strings.ReplaceAll(comment, `"`, `\"`)
	return `"` + comment + `"`
}

func checkMilkyFriendAddVerify(comment string, toMatch string) bool {
	if toMatch == "" {
		return true
	}

	matches := milkyFriendRequestAnswerPattern.FindAllStringSubmatch(comment, -1)
	answers := make([]string, 0, len(matches))
	for _, match := range matches {
		answer := strings.TrimSpace(strings.ReplaceAll(match[1], "\u00a0", " "))
		answers = append(answers, answer)
	}

	expectedItems := milkyFriendRequestExpectedItemPattern.Split(toMatch, -1)
	if len(expectedItems) != len(answers) {
		return false
	}

	for i, item := range expectedItems {
		expected := strings.TrimSpace(strings.ReplaceAll(item, "\u00a0", " "))
		if expected != answers[i] {
			return false
		}
	}

	return true
}

func (pa *PlatformAdapterMilky) SetFriendAddRequest(initiatorUid string, approve bool, reason string) {
	log := zap.S().Named(logger.LogKeyAdapter)
	session := pa.milkySession()
	if session == nil {
		log.Warn("Milky 未连接，跳过处理好友请求")
		return
	}
	if approve {
		// 同意好友请求，目前都是 unfiltered 的
		err := session.AcceptFriendRequest(initiatorUid, false)
		if err != nil {
			log.Errorf("Failed to accept friend request: %v", err)
			return
		}
	} else {
		// 拒绝好友请求
		err := session.RejectFriendRequest(initiatorUid, false, reason)
		if err != nil {
			log.Errorf("Failed to refuse friend request: %v", err)
			return
		}
	}
}

func (pa *PlatformAdapterMilky) startServe() {
	startAdapterServeLoop(pa.EndPoint, &pa.serveMu, &pa.serveRunning, "Milky", pa.Serve)
}

func (pa *PlatformAdapterMilky) DoRelogin() bool {
	log := zap.S().Named(logger.LogKeyAdapter)
	if pa.BuiltInMode == "" {
		pa.EndPoint.Enable = true
		pa.EndPoint.State = StateConnecting
		if session := pa.milkySession(); session != nil {
			_ = session.CloseManually()
			pa.clearMilkySession(0)
		}
		log.Infof("正在重新连接 Milky 服务……")
		pa.startServe()
		return true
	}
	// 内置
	// 先断开连接
	if session := pa.milkySession(); session != nil {
		_ = session.CloseManually()
		pa.clearMilkySession(0)
	}
	// kill
	BuiltinMilkyClientKill(pa.EndPoint.Session.Parent, pa.EndPoint)
	MilkyRemoveSession(pa.EndPoint.Session.Parent, pa.EndPoint)
	go ServeMilkyBuiltIn(pa.EndPoint.Session.Parent, pa.EndPoint)
	return true
}

func (pa *PlatformAdapterMilky) SetEnable(enable bool) {
	log := zap.S().Named(logger.LogKeyAdapter)
	if pa.BuiltInMode == "" {
		if enable {
			log.Infof("正在启用Milky服务……")
			pa.EndPoint.Enable = true
			pa.EndPoint.State = StateConnecting
			session := pa.milkySession()
			switch {
			case session == nil:
				pa.startServe()
			case session.IsConnected():
				pa.EndPoint.State = StateConnected
				setEndpointLastError(pa.EndPoint, "")
			default:
				err := session.Open()
				if err == nil {
					var info *milky.LoginInfo
					info, err = session.GetLoginInfo()
					if err == nil {
						pa.EndPoint.UserID = fmt.Sprintf("QQ:%d", info.UIN)
						pa.EndPoint.Nickname = info.Nickname
						log.Infof("Milky 服务连接成功，账号<%s>(%d)", info.Nickname, info.UIN)
						pa.EndPoint.State = StateConnected
						setEndpointLastError(pa.EndPoint, "")
					}
				}
				if err != nil {
					log.Errorf("与Milky服务进行连接时出错:%s", err.Error())
					setEndpointLastError(pa.EndPoint, err.Error())
					_ = session.CloseManually()
					pa.clearMilkySession(0)
					pa.startServe()
				}
			}
		} else {
			pa.EndPoint.Enable = false
			pa.EndPoint.State = StateDisconnected
			if session := pa.milkySession(); session != nil {
				_ = session.CloseManually()
			}
			pa.clearMilkySession(0)
		}
		d := pa.EndPoint.Session.Parent
		d.LastUpdatedTime = time.Now().Unix()
		d.Save(false)
		return
	}
	if enable {
		pa.EndPoint.Enable = true
		pa.EndPoint.State = StateConnecting
		go ServeMilkyBuiltIn(pa.EndPoint.Session.Parent, pa.EndPoint)
	} else {
		if session := pa.milkySession(); session != nil {
			_ = session.CloseManually()
			pa.clearMilkySession(0)
		}
		BuiltinMilkyClientKill(pa.EndPoint.Session.Parent, pa.EndPoint)
		pa.EndPoint.State = StateDisconnected
		pa.EndPoint.Enable = false
		d := pa.EndPoint.Session.Parent
		d.LastUpdatedTime = time.Now().Unix()
		d.Save(false)
	}
}

func ParseMessageToMilky(send []message.IMessageElement) []milky.IMessageElement {
	log := zap.S().Named(logger.LogKeyAdapter)
	var elements []milky.IMessageElement
	for _, elem := range send {
		switch e := elem.(type) {
		case *message.TextElement:
			elements = append(elements, &milky.TextElement{Text: e.Content})
		case *message.ImageElement:
			log.Debugf("Image: %s", e.URL)
			elements = append(elements, &milky.ImageElement{URI: e.URL, Summary: e.File.File, SubType: "normal"})
		case *message.AtElement:
			log.Debugf("At user: %s", e.Target)
			if uid, err := strconv.ParseInt(e.Target, 10, 64); err == nil {
				elements = append(elements, &milky.AtElement{UserID: uid})
			}
		case *message.ReplyElement:
			if seq, err := strconv.ParseInt(e.ReplySeq, 10, 64); err == nil {
				elements = append(elements, &milky.ReplyElement{MessageSeq: seq})
			}
		case *message.RecordElement:
			log.Debugf("Record: %s", e.File.URL)
			elements = append(elements, &milky.RecordElement{URI: e.File.URL})
		case *message.PokeElement:
			continue
		default:
			log.Warnf("Unsupported message element type: %T", elem)
		}
	}
	return elements
}

func (pa *PlatformAdapterMilky) SendToPerson(ctx *MsgContext, uid string, text string, flag string) {
	log := zap.S().Named(logger.LogKeyAdapter)
	send := message.ConvertStringMessage(text)
	elements := ParseMessageToMilky(send)
	id, err := strconv.ParseInt(ExtractQQUserID(uid), 10, 64)
	if err != nil {
		log.Errorf("Invalid user ID %s: %v", uid, err)
		return
	}
	if len(elements) == 0 {
		log.Warnf("Skipping Milky private message to %s: no supported message elements", uid)
		return
	}
	session := pa.milkySession()
	if session == nil {
		log.Warnf("Milky 未连接，私聊消息未发出: %s", uid)
		return
	}
	ret, err := session.SendPrivateMessage(id, &elements)
	if err != nil {
		log.Errorf("Failed to send private message to %s: %v", uid, err)
		return
	}
	pa.EndPoint.Session.OnMessageSend(ctx, &Message{
		Platform:    "QQ",
		MessageType: "private",
		Message:     text,
		Sender: SenderBase{
			UserID:   pa.EndPoint.UserID,
			Nickname: pa.EndPoint.Nickname,
		},
		RawID: ret.MessageSeq,
	}, flag)
}

func (pa *PlatformAdapterMilky) SendToGroup(ctx *MsgContext, groupID string, text string, flag string) {
	log := zap.S().Named(logger.LogKeyAdapter)
	send := message.ConvertStringMessage(text)
	elements := ParseMessageToMilky(send)
	id, err := strconv.ParseInt(ExtractQQGroupID(groupID), 10, 64)
	if err != nil {
		log.Errorf("Invalid group ID %s: %v", groupID, err)
		return
	}
	nudgeTargets := make([]int64, 0)
	for _, element := range send {
		poke, ok := element.(*message.PokeElement)
		if !ok {
			continue
		}
		userID, parseErr := strconv.ParseInt(poke.Target, 10, 64)
		if parseErr != nil || userID <= 0 {
			log.Warnf("Skipping invalid Milky group nudge target %q", poke.Target)
			continue
		}
		nudgeTargets = append(nudgeTargets, userID)
	}
	if len(elements) == 0 && len(nudgeTargets) == 0 {
		log.Warnf("Skipping Milky group message to %s: no supported message elements", groupID)
		return
	}
	session := pa.milkySession()
	if session == nil {
		log.Warnf("Milky 未连接，群消息未发出: %s", groupID)
		return
	}
	var ret *milky.MessageRet
	if len(elements) == 0 {
		ret = &milky.MessageRet{}
	} else {
		ret, err = session.SendGroupMessage(id, &elements)
	}
	if err != nil {
		log.Errorf("Failed to send group message to %s: %v", groupID, err)
		return
	}
	go func(targets []int64) {
		for _, userID := range targets {
			log.Debugf("Sending group Nudge: %d", userID)
			_ = session.SendGroupNudge(id, userID)
			doSleepQQ(ctx)
		}
	}(nudgeTargets)
	pa.EndPoint.Session.OnMessageSend(ctx, &Message{
		Platform:    "QQ",
		MessageType: "group",
		Message:     text,
		GroupID:     groupID,
		Sender: SenderBase{
			UserID:   pa.EndPoint.UserID,
			Nickname: pa.EndPoint.Nickname,
		},
		RawID: ret.MessageSeq,
	}, flag)
}

func (pa *PlatformAdapterMilky) SendFileToPerson(ctx *MsgContext, userID string, path string, flag string) {
	pa.SendToPerson(ctx, userID, fmt.Sprintf("[尝试发送文件: %s，但不支持]", filepath.Base(path)), flag)
}

func (pa *PlatformAdapterMilky) SendFileToGroup(_ *MsgContext, groupID string, path string, _ string) {
	log := zap.S().Named(logger.LogKeyAdapter)
	id := ExtractQQGroupID(groupID)
	rawID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		log.Errorf("Invalid group ID %s: %v", groupID, err)
		return
	}
	filename := filepath.Base(path)
	if strings.HasPrefix(path, "files://") {
		path = "file://" + path[len("files://"):]
	}
	session := pa.milkySession()
	if session == nil {
		log.Warnf("Milky 未连接，跳过发送群文件: %s", groupID)
		return
	}
	_, err = session.UploadGroupFile(rawID, path, filename, "")
	if err != nil {
		log.Errorf("Failed to send file to group %s: %v", groupID, err)
		return
	}
}

func (pa *PlatformAdapterMilky) QuitGroup(ctx *MsgContext, groupID string) {
	log := zap.S().Named(logger.LogKeyAdapter)
	id, err := strconv.ParseInt(ExtractQQGroupID(groupID), 10, 64)
	if err != nil {
		log.Errorf("Invalid group ID %s: %v", groupID, err)
		return
	}
	session := pa.milkySession()
	if session == nil {
		log.Warnf("Milky 未连接，跳过退群: %s", groupID)
		return
	}
	err = session.QuitGroup(id)
	if err != nil {
		log.Errorf("Failed to quit group %s: %v", groupID, err)
		return
	}
	log.Infof("Successfully quit group %s", groupID)
}

func (pa *PlatformAdapterMilky) GetGroupMemberInfo(groupID string, userID string) (*milky.GroupMemberInfo, error) {
	return pa.getGroupMemberInfo(groupID, userID, false)
}

func (pa *PlatformAdapterMilky) getGroupMemberInfo(groupID string, userID string, noCache bool) (*milky.GroupMemberInfo, error) {
	if pa == nil {
		return nil, errors.New("milky session unavailable")
	}
	session := pa.milkySession()
	if session == nil {
		return nil, errors.New("milky session unavailable")
	}

	rawGroupID := strings.TrimSpace(ExtractQQGroupID(groupID))
	rawUserID := strings.TrimSpace(ExtractQQUserID(userID))
	if rawGroupID == "" || rawUserID == "" {
		return nil, errors.New("cannot resolve milky group/user id")
	}

	groupIDInt, err := strconv.ParseInt(rawGroupID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid milky group id %q: %w", groupID, err)
	}
	userIDInt, err := strconv.ParseInt(rawUserID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid milky user id %q: %w", userID, err)
	}

	return session.GetGroupMemberInfo(groupIDInt, userIDInt, noCache)
}

func (pa *PlatformAdapterMilky) SetGroupCardName(ctx *MsgContext, cardName string) {
	log := zap.S().Named(logger.LogKeyAdapter)
	groupID := ctx.Group.GroupID
	rawGroupID := ExtractQQGroupID(groupID)
	rawGroupIDInt, err := strconv.ParseInt(rawGroupID, 10, 64)
	if err != nil {
		log.Errorf("Invalid group ID %s: %v", groupID, err)
		return
	}
	userID := ctx.Player.UserID
	rawUserID := ExtractQQUserID(userID)
	rawUserIDInt, err := strconv.ParseInt(rawUserID, 10, 64)
	if err != nil {
		log.Errorf("Invalid user ID %s: %v", userID, err)
		return
	}
	session := pa.milkySession()
	if session == nil {
		log.Warnf("Milky 未连接，跳过设置群名片: %s", groupID)
		return
	}
	err = session.SetGroupMemberCard(rawGroupIDInt, rawUserIDInt, cardName)
	if err != nil {
		log.Errorf("Failed to set group card name for %s in group %s: %v", userID, groupID, err)
	}
}

func (pa *PlatformAdapterMilky) MemberBan(_ string, _ string, _ int64) {}

func (pa *PlatformAdapterMilky) MemberKick(_ string, _ string) {}

func (pa *PlatformAdapterMilky) EditMessage(_ *MsgContext, _, _ string) {}

func (pa *PlatformAdapterMilky) RecallMessage(_ *MsgContext, _ string) {}

func ExtractQQUserID(id string) string {
	if strings.HasPrefix(id, "QQ:") {
		return id[len("QQ:"):]
	}
	return id
}

func ExtractQQGroupID(id string) string {
	if strings.HasPrefix(id, "QQ-Group:") {
		return id[len("QQ-Group:"):]
	}
	return id
}
