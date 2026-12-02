package dice

import (
	"runtime/debug"
	"sync"
	"time"

	"go.uber.org/zap"

	"Scardice-core/logger"
)

// adapterRetryDelay 复用 OneBot 的分段退避策略：前 5 次 2/4/8/16/32 秒，
// 之后 1/2/5 分钟，10 分钟封顶。attempt 从 1 开始。
func adapterRetryDelay(attempt uint) time.Duration {
	if attempt == 0 {
		attempt = 1
	}
	return onebotRetryDelay(attempt)
}

// sleepWhileEnabled 分段等待，用户禁用端点或端点被移除时在 1 秒内返回 false。
func sleepWhileEnabled(ep *EndPointInfo, d time.Duration) bool {
	if ep == nil {
		return false
	}
	deadline := time.Now().Add(d)
	for {
		if !ep.Enable {
			return false
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return ep.Enable
		}
		step := time.Second
		if remaining < step {
			step = remaining
		}
		time.Sleep(step)
	}
}

// setEndpointLastError 记录最近一次失败原因，成功时传空字符串清空。
// 调用方负责脱敏，不能把 token 等凭据写进这里。
func setEndpointLastError(ep *EndPointInfo, msg string) {
	if ep != nil {
		ep.LastError = msg
	}
}

func adapterRetryLogger(ep *EndPointInfo) *zap.SugaredLogger {
	if ep != nil && ep.Session != nil && ep.Session.Parent != nil && ep.Session.Parent.Logger != nil {
		return ep.Session.Parent.Logger
	}
	return zap.S().Named(logger.LogKeyAdapter)
}

// startAdapterServeLoop 以退避方式反复调用 serve，直到成功（返回 0）或端点被禁用。
// 同一适配器同时只允许一个重试循环；SetEnable 与 ServeXxx 两条入口共用它。
func startAdapterServeLoop(ep *EndPointInfo, mu *sync.Mutex, running *bool, name string, serve func() int) {
	if ep == nil || serve == nil {
		return
	}
	mu.Lock()
	if *running {
		mu.Unlock()
		return
	}
	*running = true
	mu.Unlock()

	go func() {
		log := adapterRetryLogger(ep)
		attempt := uint(0)
		defer func() {
			if r := recover(); r != nil {
				log.Errorf("%s 连接循环异常: %v\n%s", name, r, debug.Stack())
			}
			mu.Lock()
			*running = false
			mu.Unlock()
		}()
		for ep.Enable {
			attempt++
			if attempt > 1 {
				ep.State = StateConnecting
			}
			ret := func() (ret int) {
				defer func() {
					if r := recover(); r != nil {
						log.Errorf("%s 连接异常: %v\n%s", name, r, debug.Stack())
						ret = 1
					}
				}()
				return serve()
			}()
			if !ep.Enable {
				return
			}
			if ret == 0 {
				ep.State = StateConnected
				setEndpointLastError(ep, "")
				return
			}
			wait := adapterRetryDelay(attempt)
			log.Warnf("%s 连接失败，%v 后重试（第 %d 次）", name, wait, attempt)
			if !sleepWhileEnabled(ep, wait) {
				return
			}
		}
	}()
}
