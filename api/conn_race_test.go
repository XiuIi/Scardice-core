package api

import (
	"net/http"
	"sync"
	"testing"

	"Scardice-core/dice"
)

func TestImConnectionsConcurrentEndpointMutation(t *testing.T) {
	setupBackupAPITest(t)
	myDice.ImSession = &dice.IMSession{}
	myDice.ImSession.AddEndPoint(&dice.EndPointInfo{
		EndPointInfoBase: dice.EndPointInfoBase{ID: "seed", Platform: "QQ"},
	})

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			id := "ep-" + string(rune('a'+i%26))
			myDice.ImSession.AddEndPoint(&dice.EndPointInfo{
				EndPointInfoBase: dice.EndPointInfoBase{ID: id, Platform: "QQ"},
			})
			myDice.ImSession.RemoveEndPointByID(id)
		}
	}()

	for i := 0; i < 500; i++ {
		rec := performReplyAPIRequest(t, http.MethodGet, "/sd-api/im_connections", "", backupAPITestToken, ImConnections)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
	}
	close(stop)
	wg.Wait()
}

func TestIsLoopbackListenAddress(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:4001":   true,
		"localhost:4001":   true,
		"[::1]:4001":       true,
		"0.0.0.0:4001":     false,
		":4001":            false,
		"192.168.1.2:4001": false,
	}
	for address, want := range cases {
		if got := isLoopbackListenAddress(address); got != want {
			t.Fatalf("isLoopbackListenAddress(%q) = %v, want %v", address, got, want)
		}
	}
}
