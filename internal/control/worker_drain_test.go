package control

import (
	"context"
	"errors"
	"testing"

	"go.temporal.io/sdk/activity"
)

func TestInstalledActivityDrainWaitsAndFencesLateCallbacks(t *testing.T) {
	drain := &activityDrain{}
	started := make(chan struct{})
	finish, release := context.WithCancel(t.Context())
	defer release()
	wrapped := drainedActivity(drain, func(_ context.Context, input string) (string, error) {
		if input != "active" {
			t.Error("closing worker started another callback")
			return "", nil
		}
		close(started)
		<-finish.Done()
		return "done", nil
	})
	active := make(chan string, 1)
	go func() {
		value, _ := wrapped(t.Context(), "active")
		active <- value
	}()
	<-started
	drain.stop()
	if _, err := wrapped(t.Context(), "late"); !errors.Is(err, activity.ErrResultPending) {
		t.Fatalf("late callback was not fenced: %v", err)
	}
	drained := make(chan struct{})
	go func() { drain.running.Wait(); close(drained) }()
	select {
	case <-drained:
		t.Fatal("drain returned while an effect was in progress")
	default:
	}
	release()
	<-drained
	if got := <-active; got != "done" {
		t.Fatalf("in-flight result was lost: %q", got)
	}
}
