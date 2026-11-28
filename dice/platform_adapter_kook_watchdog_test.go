package dice

import (
	"errors"
	"strings"
	"sync/atomic"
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
			got := kookLinkWatchdogShouldForce(tt.enabled, tt.state, tt.lastConnected, tt.downAt, now, kookLinkMinDownDuration)
			if got != tt.want {
				t.Fatalf("shouldForce = %v, want %v", got, tt.want)
			}
		})
	}
}

// 看门狗在「探测连续失败后恢复」时触发一次完整重连；触发动作在测试中
// 被替换，不会真的重登。
func TestKookLinkWatchdogForcesAfterRecovery(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	probeFailed := make(chan struct{}, 16)
	forced := make(chan string, 4)
	withKookLinkWatchdogTestVars(t,
		10*time.Millisecond,
		time.Millisecond,
		time.Millisecond,
		time.Minute,
		time.Hour,
		func(string, time.Duration) error {
			if down.Load() {
				select {
				case probeFailed <- struct{}{}:
				default:
				}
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

	// 等首次探测和 2 秒复查都失败（两个域名各一次），确认看门狗已判定断网。
	for i := 0; i < 4; i++ {
		select {
		case <-probeFailed:
		case <-time.After(time.Second):
			t.Fatal("watchdog did not observe the outage")
		}
	}
	down.Store(false)

	select {
	case reason := <-forced:
		if reason != "网络闪断恢复" {
			t.Fatalf("reconnect reason = %q, want 网络闪断恢复", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog did not force a full reconnect after network recovery")
	}
}

// 如果 SDK 在断网期间已经重连成功（会话时间晚于断网时间），看门狗不能
// 再断开新连接。
func TestKookLinkWatchdogKeepsSessionEstablishedAfterOutage(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	probeFailed := make(chan struct{}, 16)
	forced := make(chan string, 1)
	withKookLinkWatchdogTestVars(t,
		10*time.Millisecond,
		time.Millisecond,
		time.Millisecond,
		time.Minute,
		time.Hour,
		func(string, time.Duration) error {
			if down.Load() {
				select {
				case probeFailed <- struct{}{}:
				default:
				}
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

	for i := 0; i < 4; i++ {
		select {
		case <-probeFailed:
		case <-time.After(time.Second):
			t.Fatal("watchdog did not observe the outage")
		}
	}
	down.Store(false)

	select {
	case reason := <-forced:
		t.Fatalf("watchdog should not reconnect a fresh session, got reason %q", reason)
	case <-time.After(150 * time.Millisecond):
	}
}

// 网络一直正常、但端点长时间停在「连接中」时，看门狗必须强制完整重登，
// 覆盖 SDK resume 预算耗尽后不再重试的僵死状态。
func TestKookLinkWatchdogForcesStalledConnecting(t *testing.T) {
	forced := make(chan string, 4)
	withKookLinkWatchdogTestVars(t,
		10*time.Millisecond,
		time.Millisecond,
		time.Millisecond,
		time.Hour,
		30*time.Millisecond,
		func(string, time.Duration) error { return nil },
		func(_ *PlatformAdapterKook, reason string) {
			select {
			case forced <- reason:
			default:
			}
		},
	)

	ep := &EndPointInfo{EndPointInfoBase: EndPointInfoBase{Enable: true, State: StateConnecting}}
	pa := &PlatformAdapterKook{EndPoint: ep}

	pa.startKookLinkWatchdog()
	defer func() {
		pa.stopKookLinkWatchdog()
		time.Sleep(20 * time.Millisecond)
	}()

	select {
	case reason := <-forced:
		if reason != "连接中僵死" {
			t.Fatalf("reconnect reason = %q, want 连接中僵死", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog did not force a reconnect for a stalled connecting endpoint")
	}
}

// 网络还没恢复时，即使「连接中」已经超时也不能重登；恢复后再触发。
func TestKookLinkWatchdogStalledConnectingWaitsForNetwork(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	forced := make(chan string, 4)
	withKookLinkWatchdogTestVars(t,
		10*time.Millisecond,
		time.Millisecond,
		time.Millisecond,
		time.Hour,
		20*time.Millisecond,
		func(string, time.Duration) error {
			if down.Load() {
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

	ep := &EndPointInfo{EndPointInfoBase: EndPointInfoBase{Enable: true, State: StateConnecting}}
	pa := &PlatformAdapterKook{EndPoint: ep}

	pa.startKookLinkWatchdog()
	defer func() {
		pa.stopKookLinkWatchdog()
		time.Sleep(20 * time.Millisecond)
	}()

	select {
	case reason := <-forced:
		t.Fatalf("watchdog must not reconnect while the network is down, got %q", reason)
	case <-time.After(100 * time.Millisecond):
	}

	down.Store(false)
	select {
	case reason := <-forced:
		if reason != "连接中僵死" {
			t.Fatalf("reconnect reason = %q, want 连接中僵死", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog did not force a reconnect after network recovery")
	}
}

// 探测必须同时覆盖 WS 网关和 REST 域名，任一失败都视为网络不健康。
func TestKookLinkProbeAllAddresses(t *testing.T) {
	addresses := []string{"nws.test:443", "www.test:443"}
	var probed atomic.Int32
	dial := func(addr string, _ time.Duration) error {
		probed.Add(1)
		if addr == "www.test:443" {
			return errors.New("dns failure")
		}
		return nil
	}

	err := kookLinkProbe(addresses, dial)
	if err == nil {
		t.Fatal("probe should fail when one dependency is unreachable")
	}
	if !strings.Contains(err.Error(), "www.test:443") {
		t.Fatalf("probe error = %v, want it to name the failing address", err)
	}
	if got := probed.Load(); got != 2 {
		t.Fatalf("probed %d addresses, want 2", got)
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
		time.Hour,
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

func withKookLinkWatchdogTestVars(
	t *testing.T,
	interval time.Duration,
	confirm time.Duration,
	minDown time.Duration,
	cooldown time.Duration,
	stall time.Duration,
	dial func(string, time.Duration) error,
	force func(*PlatformAdapterKook, string),
) {
	t.Helper()
	oldInterval := kookLinkProbeInterval
	oldConfirm := kookLinkConfirmDelay
	oldMinDown := kookLinkMinDownDuration
	oldCooldown := kookLinkReconnectCooldown
	oldStall := kookLinkConnectingStallTimeout
	oldAddrs := kookLinkProbeAddresses
	oldDial := kookLinkProbeDial
	oldForce := kookLinkWatchdogForce
	kookLinkProbeInterval = interval
	kookLinkConfirmDelay = confirm
	kookLinkMinDownDuration = minDown
	kookLinkReconnectCooldown = cooldown
	kookLinkConnectingStallTimeout = stall
	kookLinkProbeAddresses = []string{"nws.test:443", "www.test:443"}
	kookLinkProbeDial = dial
	kookLinkWatchdogForce = force
	t.Cleanup(func() {
		kookLinkProbeInterval = oldInterval
		kookLinkConfirmDelay = oldConfirm
		kookLinkMinDownDuration = oldMinDown
		kookLinkReconnectCooldown = oldCooldown
		kookLinkConnectingStallTimeout = oldStall
		kookLinkProbeAddresses = oldAddrs
		kookLinkProbeDial = oldDial
		kookLinkWatchdogForce = oldForce
	})
}
