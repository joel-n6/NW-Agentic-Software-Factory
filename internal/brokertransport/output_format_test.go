package brokertransport

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestBrokerFileFormat(t *testing.T) {
	for _, tc := range []struct{ name, raw, want, reason string }{
		{"missing final LF", "pass", "pass\n", ""},
		{"CRLF", "a\r\nb\r\n", "a\nb\n", ""},
		{"mixed endings", "a\r\nb\nc", "a\nb\nc\n", ""},
		{"preserve whitespace", "\tπ  \n\n", "\tπ  \n\n", ""},
		{"exact limit", strings.Repeat("x", maxArtifact-1), strings.Repeat("x", maxArtifact-1) + "\n", ""},
		{"empty", "", "", "output_empty"},
		{"whitespace", " \t\r\n", "", "output_empty"},
		{"bare CR", "a\rb", "", "output_control"},
		{"control", "a\x00b\n", "", "output_control"},
		{"markdown", "```python\npass\n```", "", "output_fence"},
		{"raw too long", strings.Repeat("x", maxArtifact-1) + "\r\n", "", "output_size"},
		{"LF would overflow", strings.Repeat("π", maxArtifact/2), "", "output_size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quoted, err := json.Marshal(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			body := strings.Replace(fixtureSSE, `"return value\n"`, string(quoted), 1)
			out, records := dispatchForTest(fixtureKey, stream(body))
			if tc.reason != "" {
				want := "provider dispatch failed: dispatch=" + permitForTest().DispatchID + " reason=" + tc.reason + " status=200"
				if out.Code != http.StatusBadGateway || len(records) != 1 || records[0] != want || strings.Contains(out.Body.String(), "response.created") {
					t.Fatalf("unexpected refusal: %d, %v", out.Code, records)
				}
				return
			}
			// Both the completed message and the final response must carry the same file.
			want, err := json.Marshal(tc.want)
			if err != nil {
				t.Fatal(err)
			}
			if out.Code != http.StatusOK || len(records) != 0 || strings.Count(out.Body.String(), `"text":`+string(want)) != 2 {
				t.Fatalf("unexpected projection: %d, %v", out.Code, records)
			}
		})
	}
}
