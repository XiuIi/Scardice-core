package Milky_go_sdk

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type nopLogger struct{}

func (nopLogger) Infof(string, ...interface{})  {}
func (nopLogger) Errorf(string, ...interface{}) {}
func (nopLogger) Debugf(string, ...interface{}) {}
func (nopLogger) Warnf(string, ...interface{})  {}
func (nopLogger) Info(...interface{})           {}
func (nopLogger) Error(...interface{})          {}
func (nopLogger) Debug(...interface{})          {}
func (nopLogger) Warn(...interface{})           {}

func TestSessionReconnectsAfterSilentPeer(t *testing.T) {
	oldInterval, oldInitial, oldMax := heartbeatInterval, reconnectInitialWait, reconnectMaxWait
	heartbeatInterval = 100 * time.Millisecond
	reconnectInitialWait = 50 * time.Millisecond
	reconnectMaxWait = 200 * time.Millisecond
	defer func() {
		heartbeatInterval, reconnectInitialWait, reconnectMaxWait = oldInterval, oldInitial, oldMax
	}()

	var connections atomic.Int32
	reconnectedOnServer := make(chan struct{}, 1)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if connections.Add(1) > 1 {
			select {
			case reconnectedOnServer <- struct{}{}:
			default:
			}
		}
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	s, err := New("ws"+srv.URL[len("http"):], srv.URL, "", nopLogger{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	disconnected := make(chan error, 4)
	reconnected := make(chan struct{}, 4)
	s.OnDisconnect = func(err error) {
		select {
		case disconnected <- err:
		default:
		}
	}
	s.OnReconnect = func() {
		select {
		case reconnected <- struct{}{}:
		default:
		}
	}
	if err := s.Open(); err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = s.CloseManually() }()

	select {
	case <-disconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("silent peer did not trigger OnDisconnect")
	}
	select {
	case <-reconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("session did not reconnect")
	}
	select {
	case <-reconnectedOnServer:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive the reconnect")
	}
	if !s.IsConnected() {
		t.Fatal("session should be connected after reconnect")
	}
}

func TestSessionManualCloseDoesNotReconnect(t *testing.T) {
	oldInterval := heartbeatInterval
	heartbeatInterval = 100 * time.Millisecond
	defer func() { heartbeatInterval = oldInterval }()

	connected := make(chan struct{}, 1)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		select {
		case connected <- struct{}{}:
		default:
		}
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	s, err := New("ws"+srv.URL[len("http"):], srv.URL, "", nopLogger{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	disconnected := make(chan error, 4)
	s.OnDisconnect = func(err error) {
		select {
		case disconnected <- err:
		default:
		}
	}
	if err := s.Open(); err != nil {
		t.Fatalf("open: %v", err)
	}
	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive the connection")
	}

	if err := s.CloseManually(); err != nil {
		t.Fatalf("manual close: %v", err)
	}
	time.Sleep(400 * time.Millisecond)
	select {
	case err := <-disconnected:
		t.Fatalf("manual close must not call OnDisconnect, got %v", err)
	default:
	}
	if s.IsConnected() {
		t.Fatal("session should be disconnected after manual close")
	}
}
