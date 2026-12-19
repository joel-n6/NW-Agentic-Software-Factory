package main

import (
	"io"
	"strings"
	"testing"
)

func TestCriteriaRejectsRunBeforeReadingFiles(t *testing.T) {
	_, err := preRunCommand(t.Context(), []string{"--enrollment", "missing", "--delivery-config", "missing", "--manifest", "missing", "--criteria", "missing", "--socket", "/unused", "--run-id", "unused"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "criteria can only be checked before submission") {
		t.Fatalf("expected a pre-submission refusal, got %v", err)
	}
}
