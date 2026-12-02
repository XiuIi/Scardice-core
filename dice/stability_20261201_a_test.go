package dice

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	socketio "github.com/PaienNate/pineutil/evsocket/v2"
	milky "github.com/Szzrain/Milky-go-sdk"
	"github.com/gorilla/websocket"
	"github.com/sacOO7/gowebsocket"
	"go.uber.org/zap"
)

func TestMilkyConvertReceiveMessageHandlesMissingFields(t *testing.T) {
	pa := &PlatformAdapterMilky{}
	validGroup := &milky.GroupInfo{GroupId: 100, Name: "群"}
	validMember := &milky.GroupMemberInfo{Nickname: "成员", Role: "admin"}
	text := []milky.IMessageElement{&milky.TextElement{Text: "hi"}}

	cases := []struct {
		name    string
		msg     *milky.ReceiveMessage
		wantErr bool
		wantNil bool
	}{
		{name: "nil", msg: nil, wantErr: true, wantNil: true},
		{name: "group nil", msg: &milky.ReceiveMessage{MessageScene: "group", GroupMember: validMember, Segments: text}, wantErr: true, wantNil: true},
		{name: "group member nil", msg: &milky.ReceiveMessage{MessageScene: "group", Group: validGroup, Segments: text}, wantErr: true, wantNil: true},
		{name: "group both nil", msg: &milky.ReceiveMessage{MessageScene: "group", Segments: text}, wantErr: true, wantNil: true},
		{name: "friend nil", msg: &milky.ReceiveMessage{MessageScene: "friend", Segments: text}, wantErr: true, wantNil: true},
		{name: "segments empty", msg: &milky.ReceiveMessage{MessageScene: "group", Group: validGroup, GroupMember: validMember}, wantErr: false, wantNil: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := pa.convertReceiveMessage(tc.msg)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got msg=%+v", msg)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantNil && msg != nil {
				t.Fatalf("expected nil message, got %+v", msg)
			}
		})
	}

	msg, err := pa.convertReceiveMessage(&milky.ReceiveMessage{
		MessageScene: "group",
		Group:        validGroup,
		GroupMember:  validMember,
		Segments:     text,
	})
	if err != nil || msg == nil {
		t.Fatalf("valid group message: msg=%+v err=%v", msg, err)
	}
	if msg.GroupID != "QQ-Group:100" || msg.MessageType != "group" || msg.Sender.GroupRole != "admin" {
		t.Fatalf("unexpected converted message: %+v", msg)
	}
}

func TestRecoverMilkyEventSwallowsPanic(t *testing.T) {
	log := zap.NewNop().Sugar()
	func() {
		defer recoverMilkyEvent(log, "test")
		panic("boom")
	}()
}

func TestOfficialQQSessionManagerIsolated(t *testing.T) {
	m1 := newOfficialQQSessionManager()
	m2 := newOfficialQQSessionManager()
	if m1 == nil || m2 == nil {
		t.Fatal("session manager must not be nil")
	}
	if m1 == m2 {
		t.Fatal("each official QQ account must get its own session manager")
	}
}

func TestOnebotTakeActiveReverseSessionOnlyOnce(t *testing.T) {
	p := &PlatformAdapterOnebot{activeReverseSessionID: "A"}
	if !p.takeActiveReverseSession() {
		t.Fatal("first disconnect of an active session should be handled")
	}
	if p.takeActiveReverseSession() {
		t.Fatal("duplicate disconnect must not be handled twice")
	}
	if p.activeReverseSessionID != "" {
		t.Fatalf("active session id should be cleared, got %q", p.activeReverseSessionID)
	}
}

func TestOnebotStaleReverseSessionDoesNotAffectCurrent(t *testing.T) {
	p := &PlatformAdapterOnebot{}
	a := &socketio.WebsocketWrapper{UUID: "A"}
	b := &socketio.WebsocketWrapper{UUID: "B"}
	p.setCurrentConnection(a)
	p.activeReverseSessionID = "A"

	p.setCurrentConnection(b)
	p.activeReverseSessionID = "B"
	if p.isCurrentKws(a) {
		t.Fatal("A should no longer be current after B connects")
	}
	if !p.isCurrentKws(b) {
		t.Fatal("B should be current")
	}
	if p.activeReverseSessionID != "B" {
		t.Fatal("stale A disconnect must not clear B's active session")
	}
}

func TestOnebotReversePeerLostOnlyFromConnected(t *testing.T) {
	ep := &EndPointInfo{EndPointInfoBase: EndPointInfoBase{Enable: true}}
	ep.Session = &IMSession{}
	p := &PlatformAdapterOnebot{EndPoint: ep, logger: zap.NewNop().Sugar()}
	p.ensureFSM()

	p.sm.SetState("waiting")
	if p.sm.Can("reverse_peer_lost") {
		t.Fatal("reverse_peer_lost must be rejected while waiting (handshake failed)")
	}
	p.sm.SetState("connected")
	if !p.sm.Can("reverse_peer_lost") {
		t.Fatal("reverse_peer_lost must be accepted while connected")
	}
}

func TestOnebotReverseIdleExpiredRequiresHeartbeat(t *testing.T) {
	old := onebotReverseIdleTimeout
	onebotReverseIdleTimeout = 90 * time.Second
	defer func() { onebotReverseIdleTimeout = old }()

	now := time.Now()
	p := &PlatformAdapterOnebot{}

	// 没收到过任何帧：不启用。
	if p.reverseIdleExpired(now) {
		t.Fatal("must not expire before any frame is received")
	}

	// 没收到心跳：不启用，避免误杀不提供心跳的实现。
	p.lastRecv.Store(now.Add(-time.Hour).UnixNano())
	if p.reverseIdleExpired(now) {
		t.Fatal("must not expire without heartbeat")
	}

	// 见过心跳但最近有帧：不启用。
	p.heartbeatSeen.Store(true)
	p.lastRecv.Store(now.Add(-time.Second).UnixNano())
	if p.reverseIdleExpired(now) {
		t.Fatal("must not expire when frames keep arriving")
	}

	// 见过心跳且静默超过阈值：超时。
	p.lastRecv.Store(now.Add(-91 * time.Second).UnixNano())
	if !p.reverseIdleExpired(now) {
		t.Fatal("must expire after idle timeout when heartbeat was seen")
	}

	// lastRecv 为 0 时不能因为 Unix(0,0) 被判超时。
	p.lastRecv.Store(0)
	if p.reverseIdleExpired(now) {
		t.Fatal("zero lastRecv must not expire")
	}
}

func TestRunAfterLoadedContinuesAfterPanic(t *testing.T) {
	d := &Dice{}
	executed := false
	d.RunAfterLoaded = []func(){
		func() { panic("boom") },
		func() { executed = true },
	}
	d.runAfterLoadedCallbacks()
	if !executed {
		t.Fatal("callback after a panicking callback must still run")
	}
	if len(d.RunAfterLoaded) != 0 {
		t.Fatal("callbacks should be cleared after running")
	}
}

func TestConfigManagerSnapshotIsolated(t *testing.T) {
	cm := NewConfigManager("test")
	cm.Plugins["p"] = &PluginConfig{
		PluginName: "p",
		Configs: map[string]*ConfigItem{
			"k": {Key: "k", Value: []string{"a"}, DefaultValue: []string{"a"}, Option: []string{"a"}},
		},
		OrderedConfigKeys: []string{"k"},
	}
	snap := cm.Snapshot()
	item := cm.Plugins["p"].Configs["k"]
	item.Value.([]string)[0] = "changed"
	item.Option.([]string)[0] = "changed"
	cm.Plugins["p"].OrderedConfigKeys[0] = "changed"
	cm.Plugins["p"].Configs["new"] = &ConfigItem{Key: "new"}

	if snap["p"].Configs["k"].Value.([]string)[0] != "a" {
		t.Fatal("snapshot value must not share underlying slice")
	}
	if snap["p"].Configs["k"].Option.([]string)[0] != "a" {
		t.Fatal("snapshot option must not share underlying slice")
	}
	if snap["p"].OrderedConfigKeys[0] != "k" {
		t.Fatal("snapshot ordered keys must be copied")
	}
	if _, ok := snap["p"].Configs["new"]; ok {
		t.Fatal("snapshot must not see later additions")
	}
}

func TestSleepWhileEnabledStopsOnDisable(t *testing.T) {
	ep := &EndPointInfo{EndPointInfoBase: EndPointInfoBase{Enable: false}}
	start := time.Now()
	if sleepWhileEnabled(ep, 10*time.Second) {
		t.Fatal("sleep should report disabled")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("disabled endpoint should not wait the full duration, took %v", elapsed)
	}
}

func TestAdapterServeLoopRetriesUntilSuccess(t *testing.T) {
	ep := &EndPointInfo{EndPointInfoBase: EndPointInfoBase{Enable: true}}
	ep.Session = &IMSession{}
	var mu sync.Mutex
	running := false
	var calls atomic.Int32
	done := make(chan struct{})
	startAdapterServeLoop(ep, &mu, &running, "test", func() int {
		if calls.Add(1) < 2 {
			return 1
		}
		close(done)
		return 0
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("serve loop did not retry after first failure")
	}
	if calls.Load() < 2 {
		t.Fatalf("expected at least 2 attempts, got %d", calls.Load())
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		stillRunning := running
		mu.Unlock()
		if !stillRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("serve loop should stop after success")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ep.State != StateConnected {
		t.Fatalf("state = %v, want connected", ep.State)
	}
}

func TestDeckSnapshotConcurrentWithWrites(t *testing.T) {
	d := &Dice{}
	d.DeckList = []*DeckInfo{{Filename: "a"}}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			d.LockDecks()
			d.DeckList = append(d.DeckList, &DeckInfo{Filename: "b"})
			d.UnlockDecks()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			if len(d.DeckListSnapshot()) == 0 {
				t.Error("snapshot should not be empty")
				return
			}
		}
	}()
	wg.Wait()
}

func TestGocqReadTimeoutDropsSilentSocket(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// 保持连接但不发送任何帧，模拟半死协议端。
		select {
		case <-stop:
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	defer close(stop)

	socket := gowebsocket.New("ws" + strings.TrimPrefix(srv.URL, "http"))
	socket.Timeout = 200 * time.Millisecond
	disconnected := make(chan struct{}, 1)
	socket.OnDisconnected = func(error, gowebsocket.Socket) {
		select {
		case disconnected <- struct{}{}:
		default:
		}
	}
	go socket.Connect()

	select {
	case <-disconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("silent websocket was not closed by read timeout")
	}
}
