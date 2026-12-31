package main

import (
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"strings"
	"testing"
)

func TestRepairInputRejectedBeforeInstallation(t *testing.T) {
	for _, raw := range []string{"", "{}", "not json", `{"payload":"arbitrary"}`, `{"decision":{},"decision":{}}`, `{} {}`, strings.Repeat(" ", jsoninput.MaxDraftRepairBytes) + "{}"} {
		if v, err := decideRepair(t.Context(), strings.NewReader(raw)); err == nil || v != nil {
			t.Fatal("accepted malformed repair input")
		}
	}
	if v, err := run(t.Context(), []string{"repair", "unused"}, strings.NewReader("{}")); err == nil || v != nil {
		t.Fatal("accepted a caller-selected file")
	}
}
