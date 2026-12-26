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

func TestSubmitCriteriaNeedsAllInputs(t *testing.T) {
	for _, args := range [][]string{
		{"--criteria="}, {"--delivery-config", "config"}, {"--reviewed-inputs-sha256", strings.Repeat("a", 64)},
		{"--criteria", "criteria", "--delivery-config", "config"},
		{"--criteria", "criteria", "--delivery-config", "config", "--reviewed-inputs-sha256", "bad"},
	} {
		_, err := execute(t.Context(), append([]string{"submit"}, args...), io.Discard)
		if err == nil || !strings.Contains(err.Error(), "checked submission requires") {
			t.Fatalf("partial checklist %v: %v", args, err)
		}
	}
}
