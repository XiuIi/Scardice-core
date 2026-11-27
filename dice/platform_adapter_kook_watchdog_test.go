package dice

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// 会话建立时间早于断网时间，且断网超过最小时长，才允许看门狗强制重连。
func TestKookLinkWatchdogShouldForce(t *testing.T) {
	now := time.Now()
	downAt := now.Add(-10 * time.Second)
	oldSession := downAt.Add(-time.Minute)
	newSession := downAt.Add(time.Second)

	cases := []struct {
		name          string
		enabled       bool
		state         EndpointState
		lastConnected time.Time
		downAt        time.Time
		want          bool
	}{
		{"会话早于断网", true, StateConnected, oldSession, downAt, true},
		{"端点已禁用", false, StateConnected, oldSession, downAt, false},
		{"正在连接", true, StateConnecting, oldSession, downAt, false},
		{"连接失败", true, StateConnectionFailed, oldSession, downAt, false},
		{"断网期间已重连", true, StateConnected, newSession, downAt, false},
		{"断网时间太短", true, StateConnected, oldSession, now.Add(-time.Second), false},
		{"没有会话时间", true, StateConnected, time.Time{}, downAt, false},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := kookLinkWatchdogShouldForce(tt.enabled, tt.state, tt.lastConnected, tt.downAt, now)
			if got != tt.want {
				t.Fatalf("shouldForce = %v, want %v", got, tt.want)
			}
		})
	}
}

// 看门狗在「探测失败若干次后恢复」时触发一次完整重连；触发动作在测试中
// 被替换，不会真的重登。
func TestKookLinkWatchdogForcesAfterRecovery(t *testing.T) {
	forced := make(chan string, 4)
	withKookLinkWatchdogTestVars(t,
		10*time.Millisecond,
		time.Millisecond,
		time.Millisecond,
		time.Minute,
		func(string, time.Duration) error {
			// 先失败两次，模拟一次短闪断，之后恢复。
			forcedMu.Lock()
			forcedCalls++
			n := forcedCalls
			forcedMu.Unlock()
			if n <= 2 {
				return errors.New("network down")
			}
			return nil
		},
		func(_ *PlatformAdapterKook, reason string) {
			select {
			case forced <- reason:
			default:
			}
		},
	)

	ep := &EndPointInfo{EndPointInfoBase: EndPointInfoBase{Enable: true, State: StateConnected}}
	pa := &PlatformAdapterKook{EndPoint: ep}
	// 当前会话早于即将发生的断网。
	pa.kookLastConnectedUnix.Store(time.Now().Add(-time.Minute).UnixNano())

	pa.startKookLinkWatchdog()
	defer func() {
		pa.stopKookLinkWatchdog()
		time.Sleep(20 * time.Millisecond)
	}()

	select {
	case reason := <-forced:
		if reason == "" {
			t.Fatal("empty reconnect reason")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog did not force a full reconnect after network recovery")
	}
}

// 如果 SDK 在断网期间已经重连成功（会话时间晚于断网时间），看门狗不能
// 再断开新连接。
func TestKookLinkWatchdogKeepsSessionEstablishedAfterOutage(t *testing.T) {
	forced := make(chan string, 1)
	withKookLinkWatchdogTestVars(t,
		10*time.Millisecond,
		time.Millisecond,
		time.Millisecond,
		time.Minute,
		func(string, time.Duration) error {
			forcedMu.Lock()
			forcedCalls++
			n := forcedCalls
			forcedMu.Unlock()
			if n <= 2 {
				return errors.New("network down")
			}
			return nil
		},
		func(_ *PlatformAdapterKook, reason string) {
			select {
			case forced <- reason:
			default:
			}
		},
	)

	ep := &EndPointInfo{EndPointInfoBase: EndPointInfoBase{Enable: true, State: StateConnected}}
	pa := &PlatformAdapterKook{EndPoint: ep}
	// 断网之后建立的新会话。
	pa.kookLastConnectedUnix.Store(time.Now().Add(time.Hour).UnixNano())

	pa.startKookLinkWatchdog()
	defer func() {
		pa.stopKookLinkWatchdog()
		time.Sleep(20 * time.Millisecond)
	}()

	select {
	case reason := <-forced:
		t.Fatalf("watchdog should not reconnect a fresh session, got reason %q", reason)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestKookMarkConnected(t *testing.T) {
	pa := &PlatformAdapterKook{}
	if got := pa.kookLastConnectedUnix.Load(); got != 0 {
		t.Fatalf("initial lastConnected = %d, want 0", got)
	}
	before := time.Now().UnixNano()
	pa.markKookConnected()
	after := pa.kookLastConnectedUnix.Load()
	if after < before || after > time.Now().UnixNano() {
		t.Fatalf("lastConnected = %d, want within [%d, now]", after, before)
	}
}

func TestKookLinkWatchdogStartStopIdempotent(t *testing.T) {
	withKookLinkWatchdogTestVars(t,
		time.Hour,
		time.Millisecond,
		kookLinkMinDownDuration,
		kookLinkReconnectCooldown,
		func(string, time.Duration) error { return nil },
		func(*PlatformAdapterKook, string) {},
	)

	disabled := &EndPointInfo{EndPointInfoBase: EndPointInfoBase{Enable: false, State: StateDisconnected}}
	pa := &PlatformAdapterKook{EndPoint: disabled}
	pa.startKookLinkWatchdog() // 禁用端点不启动
	if pa.kookLinkWatchdogCancel != nil {
		t.Fatal("watchdog started for a disabled endpoint")
	}
	pa.stopKookLinkWatchdog() // 未启动时 stop 必须无害

	enabled := &EndPointInfo{EndPointInfoBase: EndPointInfoBase{Enable: true, State: StateConnected}}
	pa.EndPoint = enabled
	pa.startKookLinkWatchdog()
	pa.startKookLinkWatchdog() // 重复启动不应建第二个循环
	pa.stopKookLinkWatchdog()
	pa.stopKookLinkWatchdog() // 重复 stop 不应 panic
}

var (
	forcedMu    sync.Mutex
	forcedCalls int
)

func withKookLinkWatchdogTestVars(
	t *testing.T,
	interval time.Duration,
	confirm time.Duration,
	minDown time.Duration,
	cooldown time.Duration,
	dial func(string, time.Duration) error,
	force func(*PlatformAdapterKook, string),
) {
	t.Helper()
	oldInterval := kookLinkProbeInterval
	oldConfirm := kookLinkConfirmDelay
	oldMinDown := kookLinkMinDownDuration
	oldCooldown := kookLinkReconnectCooldown
	oldDial := kookLinkProbeDial
	oldForce := kookLinkWatchdogForce
	kookLinkProbeInterval = interval
	kookLinkConfirmDelay = confirm
	kookLinkMinDownDuration = minDown
	kookLinkReconnectCooldown = cooldown
	kookLinkProbeDial = dial
	kookLinkWatchdogForce = force
	forcedMu.Lock()
	forcedCalls = 0
	forcedMu.Unlock()
	t.Cleanup(func() {
		kookLinkProbeInterval = oldInterval
		kookLinkConfirmDelay = oldConfirm
		kookLinkMinDownDuration = oldMinDown
		kookLinkReconnectCooldown = oldCooldown
		kookLinkProbeDial = oldDial
		kookLinkWatchdogForce = oldForce
	})
}
