package dice

import (
	"testing"

	socketio "github.com/PaienNate/pineutil/evsocket/v2"
)

func TestOnebotSessionOwnershipHelpers(t *testing.T) {
	p := &PlatformAdapterOnebot{}
	oldKws := &socketio.WebsocketWrapper{UUID: "old"}
	newKws := &socketio.WebsocketWrapper{UUID: "new"}

	// 首次连接前没有当前会话，建连错误必须交给状态机。
	if p.isStaleKws(newKws) {
		t.Fatal("initial connect error should not be treated as stale")
	}
	p.setCurrentConnection(oldKws)
	if !p.isStaleKws(newKws) {
		t.Fatal("non-current session should be stale while another session is active")
	}
	if p.isStaleKws(oldKws) {
		t.Fatal("current session must not be stale")
	}

	// closeCurrentConnection 写入哨兵：旧连接的断线/错误不再影响新连接，
	// 但新连接的建连错误仍必须放行。
	p.closeCurrentConnection()
	if p.isStaleKws(newKws) {
		t.Fatal("sentinel should not suppress new connect errors")
	}
	if !p.isReplacedKws(newKws) {
		t.Fatal("sentinel should make old disconnect events stale")
	}
}
