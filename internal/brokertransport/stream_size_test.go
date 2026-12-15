package brokertransport

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// A small file can arrive in hundreds of events. Only the validated
// completion should be visible to the worker.
func TestDeltaHeavyProviderStream(t *testing.T) {
	const count = 400
	const delta = `event: response.output_text.delta
data: {"type":"response.output_text.delta","sequence_number":%d,"item_id":"msg_fixture","output_index":0,"content_index":0,"delta":"x"}

`
	const completed = `event: response.completed
data: {"type":"response.completed","sequence_number":%d,"response":{"id":"resp_fixture","model":"gpt-6.2-sol","status":"completed","output":[{"id":"msg_fixture","type":"message","role":"assistant","content":[{"type":"output_text","text":"%s\n"}]}],"usage":{"input_tokens":27,"output_tokens":400,"total_tokens":427}}}

`
	created, _, _ := strings.Cut(fixtureSSE, "\n\n")
	var wire strings.Builder
	wire.WriteString(created + "\n\n")
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&wire, delta, i)
	}
	fmt.Fprintf(&wire, completed, count+1, strings.Repeat("x", count))
	if wire.Len() <= 64*1024 {
		t.Fatal("fixture no longer exercises the former wire limit")
	}
	out, records := dispatchForTest(fixtureKey, stream(wire.String()))
	if out.Code != http.StatusOK || len(records) != 0 || out.Body.Len() > 64*1024 ||
		strings.Contains(out.Body.String(), "delta") || !strings.Contains(out.Body.String(), strings.Repeat("x", count)) {
		t.Fatalf("response to %d wire bytes: status %d, %d bytes, %v", wire.Len(), out.Code, out.Body.Len(), records)
	}
}

func TestProviderStreamBoundaries(t *testing.T) {
	// An SSE comment pads a valid stream to the exact wire limit.
	full := ":" + strings.Repeat("a", maxProviderStream-len(fixtureSSE)-3) + "\n\n" + fixtureSSE
	out, records := dispatchForTest(fixtureKey, stream(full))
	if out.Code != http.StatusOK || len(records) != 0 || !strings.Contains(out.Body.String(), "return value") {
		t.Fatalf("at limit: status %d, %v", out.Code, records)
	}
	for _, tc := range []struct{ name, body, reason string }{
		{"over limit", ":" + full, "response_size"},
		{"late echo", strings.Replace(full, strings.Repeat("a", len(dummyKey))+"\n\n", dummyKey+"\n\n", 1), "credential_echo"},
		{"missing completion", strings.Split(full, "event: response.completed")[0], "stream_incomplete"},
		{"large file", strings.Replace(fixtureSSE, "return value", strings.Repeat("x", 8192), 1), "output_size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, records := dispatchForTest(fixtureKey, stream(tc.body))
			if out.Code != http.StatusBadGateway || len(records) != 1 || !strings.Contains(records[0], "reason="+tc.reason) || strings.Contains(out.Body.String(), "response.created") {
				t.Fatalf("status %d, %v", out.Code, records)
			}
		})
	}
}
