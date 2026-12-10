//go:build darwin || linux

package subscription

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHarnessCancellationStopsLauncherChild(t *testing.T) {
	t.Run("login", func(t *testing.T) { checkLauncherCancellation(t, true) })
	t.Run("status", func(t *testing.T) { checkLauncherCancellation(t, false) })
}

func checkLauncherCancellation(t *testing.T, login bool) {
	t.Helper()
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	release := filepath.Join(dir, "release")
	done := filepath.Join(dir, "done")
	harness(t, "codex", `(
	echo ready > "`+ready+`"
	while [ ! -e "`+release+`" ]; do /bin/sleep 0.01; done
	echo alive > "`+done+`"
) &
wait`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var result <-chan string
	if login {
		var err error
		result, err = startLogin(ctx, Codex)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		status := make(chan string, 1)
		go func() { status <- Status(ctx, Codex) }()
		result = status
	}
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("vendor login child did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	want := Unconfirmed
	if login {
		want = "expired"
	}
	if state := <-result; state != want {
		t.Fatalf("canceled harness reported %q, want %q", state, want)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if _, err := os.Stat(done); !os.IsNotExist(err) {
		t.Fatalf("vendor child survived cancellation: %v", err)
	}
}
