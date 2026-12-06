package brokertransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestProviderUsageRetainsMeasuredDetailsThroughNativeObservation(t *testing.T) {
	const totals = `"input_tokens":27,"output_tokens":5,"total_tokens":32`
	const fixtureUsage = `,"usage":{` + totals + `,"output_tokens_details":{"reasoning_tokens":1}}`
	for _, test := range []struct {
		name, usage string
		details     map[string]int64
		deny        bool
	}{
		{name: "usage absent"},
		{name: "details omitted", usage: totals},
		{name: "empty and additive details", usage: totals + `,"input_tokens_details":{},"output_tokens_details":{"future_tokens":42}`},
		{name: "explicit zero", usage: totals + `,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}`,
			details: map[string]int64{"native_provider_cached": 0, "native_provider_reasoning": 0}},
		{name: "measured counts", usage: totals + `,"input_tokens_details":{"cached_tokens":23,"future_tokens":1},"output_tokens_details":{"reasoning_tokens":3}`,
			details: map[string]int64{"native_provider_cached": 23, "native_provider_reasoning": 3}},
		{name: "cached exceeds input", usage: totals + `,"input_tokens_details":{"cached_tokens":28}`, deny: true},
		{name: "reasoning exceeds output", usage: totals + `,"output_tokens_details":{"reasoning_tokens":6}`, deny: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			replacement := ""
			hasTotals := test.usage != ""
			if hasTotals {
				replacement = `,"usage":{` + test.usage + `}`
			}
			upstream := strings.Replace(fixtureSSE, fixtureUsage, replacement, 1)
			if upstream == fixtureSSE {
				t.Fatal("fixture usage was not replaced")
			}
			wire, err := safeStream([]byte(upstream), []byte(dummyKey), permitForTest())
			if test.deny {
				if !errors.Is(err, errProvider) || len(wire) != 0 {
					t.Fatal("contradictory usage reached worker")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(wire, []byte("future_tokens")) ||
				(!hasTotals && bytes.Contains(wire, []byte(`"usage"`))) ||
				(len(test.details) == 0 && bytes.Contains(wire, []byte("_tokens_details"))) {
				t.Fatal("broker exposed unsupported or unmeasured usage metadata")
			}
			expected := make(map[string]int64)
			if hasTotals {
				expected["native_provider_input"], expected["native_provider_output"] = 27, 5
			}
			for field, value := range test.details {
				expected[field] = value
			}
			assertNativeUsage(t, wire, expected)
		})
	}
}

func assertNativeUsage(t *testing.T, stream []byte, expected map[string]int64) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"stream": string(stream), "expected": expected})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-I", "-S", "-c", `
import json
from pathlib import Path
import runpy
import sys

native = runpy.run_path(str(Path("../adapters/lima/native.py").resolve()))
check = json.load(sys.stdin)
observation = native["provider_response"](check["stream"].encode(), ["req_fixture"])
fields = ("native_provider_input", "native_provider_output", "native_provider_cached", "native_provider_reasoning")
actual = {key: observation[key] for key in fields if key in observation}
if actual != check["expected"]:
    raise SystemExit("native worker changed which provider counts were measured")
`)
	cmd.Stdin = bytes.NewReader(data)
	if got, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native usage observation mismatch: %v: %s", err, got)
	}
}
