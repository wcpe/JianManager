package service

import (
	"encoding/json"
	"testing"
)

func TestUnwrapProbeBusinessOutput(t *testing.T) {
	raw, err := unwrapProbeBusinessOutput(json.RawMessage(`{"content":[{"type":"text","text":"{\"latestMetricSnapshot\":{\"server\":{\"observedRegions\":[{\"worldName\":\"world\"}]}}}"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"latestMetricSnapshot":{"server":{"observedRegions":[{"worldName":"world"}]}}}` {
		t.Fatalf("unexpected unwrapped payload: %s", raw)
	}
}

func TestProbeUnavailableReason(t *testing.T) {
	for _, test := range []struct {
		message string
		want    string
	}{
		{message: "探针未连接", want: "PROBE_DISCONNECTED"},
		{message: "probe not deployed", want: "PROBE_NOT_DEPLOYED"},
		{message: "upstream timeout", want: "UPSTREAM_ERROR"},
	} {
		if got := probeUnavailableReason(test.message); got != test.want {
			t.Fatalf("probeUnavailableReason(%q) = %q, want %q", test.message, got, test.want)
		}
	}
}
