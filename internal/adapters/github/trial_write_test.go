package github

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTrialWriteRechecksAfterPreflight(t *testing.T) {
	revoked := errors.New("revision changed")
	current := true
	pub := TrialPublisher{Guard: func(context.Context) error {
		if !current {
			return revoked
		}
		return nil
	}}
	calls := 0
	write := func() error { calls++; return nil }
	expires := time.Now().Add(time.Minute)
	if err := pub.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	current = false
	if err := pub.guardedWrite(t.Context(), expires, write); !errors.Is(err, revoked) {
		t.Fatalf("revoked: %v", err)
	}
	current = true
	if err := pub.guardedWrite(t.Context(), time.Time{}, write); err == nil {
		t.Fatal("expired publisher")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := pub.guardedWrite(ctx, expires, write); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if err := (TrialPublisher{}).guardedWrite(t.Context(), expires, write); err == nil {
		t.Fatal("missing guard")
	}
	if calls != 0 {
		t.Fatal("unexpected write")
	}
	if err := pub.guardedWrite(t.Context(), expires, write); err != nil || calls != 1 {
		t.Fatalf("current: %v calls=%d", err, calls)
	}
}
