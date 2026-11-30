package dice

import "testing"

func TestMilkyServeRejectsEmptyGateway(t *testing.T) {
	pa := &PlatformAdapterMilky{
		EndPoint:    &EndPointInfo{},
		RestGateway: "",
		WsGateway:   "",
	}
	if got := pa.Serve(); got != 1 {
		t.Fatalf("Serve() = %d, want 1", got)
	}
	if pa.EndPoint.State != StateConnectionFailed {
		t.Fatalf("State = %d, want %d", pa.EndPoint.State, StateConnectionFailed)
	}
}
