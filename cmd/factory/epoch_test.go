package main

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestValidateEpochCommand(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	for _, tc := range []struct {
		name             string
		offset, duration time.Duration
		valid            bool
	}{
		{"full", 0, 24 * time.Hour, true},
		{"short", 0, 2 * time.Minute, true},
		{"expired", 0, time.Second, false},
		{"early", time.Hour, time.Hour, false},
		{"too long", 0, 24*time.Hour + time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issued := start.Add(tc.offset)
			args := []string{"validate-epoch", "issue-40", issued.Format(time.RFC3339), issued.Add(tc.duration).Format(time.RFC3339)}
			var out, stderr bytes.Buffer
			status := run(context.Background(), args, &out, &stderr)
			if (status == 0) != tc.valid || (out.String() == "epoch valid\n") != tc.valid {
				t.Fatalf("status %d, stdout %q, stderr %q", status, out.String(), stderr.String())
			}
		})
	}
}
