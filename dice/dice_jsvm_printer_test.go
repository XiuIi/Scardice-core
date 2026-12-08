package dice

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
)

func newTestPrinter() *PrinterFunc {
	return &PrinterFunc{d: &Dice{Logger: zap.NewNop().Sugar()}}
}

func TestPrinterExecutionIsolation(t *testing.T) {
	p := newTestPrinter()

	p.BeginExecution()
	p.Log("first")
	if got := p.EndExecution(); len(got) != 1 || got[0] != "first" {
		t.Fatalf("execution outputs = %#v, want [first]", got)
	}
	if got := p.EndExecution(); len(got) != 0 {
		t.Fatalf("second EndExecution outputs = %#v, want empty", got)
	}
}

func TestPrinterLiveLogIsBounded(t *testing.T) {
	p := newTestPrinter()
	p.StartLive()
	for i := 0; i < jsLiveLogLimit+25; i++ {
		p.Log(fmt.Sprintf("line-%d", i))
	}

	got := p.DrainLive(false)
	if len(got) != jsLiveLogLimit {
		t.Fatalf("live log length = %d, want %d", len(got), jsLiveLogLimit)
	}
	if got[0] != "line-25" {
		t.Fatalf("first live log = %q, want line-25", got[0])
	}
	if got[len(got)-1] != fmt.Sprintf("line-%d", jsLiveLogLimit+24) {
		t.Fatalf("last live log = %q", got[len(got)-1])
	}
}

func TestPrinterLiveLogExpiresWhenIdle(t *testing.T) {
	p := newTestPrinter()
	p.StartLive()
	p.mu.Lock()
	p.liveDeadline = time.Now().Add(-time.Second)
	p.mu.Unlock()

	p.Log("after-expire")
	if got := p.DrainLive(false); len(got) != 0 {
		t.Fatalf("live log after expiry = %#v, want empty", got)
	}
}

func TestPrinterConcurrentUse(t *testing.T) {
	p := newTestPrinter()
	p.StartLive()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				p.Log("live")
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				p.BeginExecution()
				p.Log("exec")
				_ = p.EndExecution()
				_ = p.DrainLive(false)
				p.StartLive()
			}
		}()
	}
	wg.Wait()
	p.StopLive()
}
