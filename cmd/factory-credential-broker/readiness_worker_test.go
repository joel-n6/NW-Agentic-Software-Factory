package main

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestReadinessChildIsBoundedAndReturnsNoKey(t *testing.T) {
	start := time.Now()
	if key, err := runReadinessChild(t.Context(), "/bin/sh", []string{"-c", "while :; do :; done"}, 30*time.Millisecond); err == nil || len(key) != 0 || time.Since(start) > 3*time.Second {
		t.Fatalf("stalled child was not bounded: key bytes %d, error %v", len(key), err)
	}
	for _, row := range []struct {
		command string
		want    bool
	}{
		{"printf '\\001'", true},
		{"printf 'synthetic-secret'", false},
		{"printf '\\001\\001'", false},
	} {
		key, err := runReadinessChild(context.Background(), "/bin/sh", []string{"-c", row.command}, time.Second)
		if (err == nil) != row.want || row.want && !bytes.Equal(key, []byte{1}) || !row.want && len(key) != 0 {
			t.Fatalf("unexpected readiness child response for %q", row.command)
		}
	}
}
