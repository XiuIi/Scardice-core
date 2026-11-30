package dice

import (
	"testing"

	"github.com/lonelyevil/kook"
)

func TestKookSetSessionIfCurrentRejectsStaleToken(t *testing.T) {
	pa := &PlatformAdapterKook{serving: true, serveToken: 2}
	session := &kook.Session{}

	if pa.setSessionIfCurrent(session, 1) {
		t.Fatal("stale serve token must not take ownership")
	}
	if pa.IntentSession != nil {
		t.Fatal("stale serve token overwrote IntentSession")
	}
	if !pa.setSessionIfCurrent(session, 2) {
		t.Fatal("current serve token should take ownership")
	}
	if pa.IntentSession != session {
		t.Fatal("current serve token did not set IntentSession")
	}
}
