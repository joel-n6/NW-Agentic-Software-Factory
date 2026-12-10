//go:build darwin || linux

package subscription

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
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
		result, err = StartLogin(ctx, Codex)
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

// A launcher that exits before the native login it started must not end the
// sign-in or put the login out of reach of cancellation.
func TestLoginSupervisesAChildThatOutlivesItsLauncher(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		dir := t.TempDir()
		ready, release, done := filepath.Join(dir, "ready"), filepath.Join(dir, "release"), filepath.Join(dir, "done")
		harness(t, "codex", `if [ "$4" = status ]; then echo 'Logged in using ChatGPT'; exit 0; fi
(
	echo ready > "`+ready+`"
	while [ ! -e "`+release+`" ]; do /bin/sleep 0.01; done
	echo finished > "`+done+`"
) &
exit 0`)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		result, err := StartLogin(ctx, Codex)
		if err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(ready); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("native login child did not start")
			}
		}
		time.Sleep(200 * time.Millisecond)
		select {
		case state := <-result:
			t.Fatalf("sign-in ended as %q while its login child was running", state)
		default:
		}
		if _, err := StartLogin(ctx, Codex); err != ErrBusy {
			t.Fatalf("second sign-in during a running login child: %v", err)
		}
		want := "ready"
		if cancelFirst {
			cancel()
			want = "expired"
		} else if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if state := <-result; state != want {
			t.Fatalf("sign-in reported %q, want %q", state, want)
		}
		cancel()
		if cancelFirst {
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			time.Sleep(150 * time.Millisecond)
			if _, err := os.Stat(done); !os.IsNotExist(err) {
				t.Fatalf("login child survived cancellation: %v", err)
			}
		}
	}
}

// The harness joins a group led by a separate guardian, so the group ID stays
// reserved after the launcher is reaped, and the group is gone afterwards.
func TestHarnessGroupIsPinnedByAGuardianAndEndsWithTheSignIn(t *testing.T) {
	record := filepath.Join(t.TempDir(), "record")
	harness(t, "codex", `case "$*" in *status) echo 'Logged in using ChatGPT' ;;
*) echo "$$ $(/bin/ps -o pgid= -p $$)" > "`+record+`" ;; esac`)
	result, err := StartLogin(t.Context(), Codex)
	if err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != "ready" {
		t.Fatalf("state %q", state)
	}
	var pid, pgid int
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscan(string(data), &pid, &pgid); err != nil || pid == pgid || pgid <= 1 {
		t.Fatalf("launcher %d is not in a separately led group %d: %v", pid, pgid, err)
	}
	if err := syscall.Kill(-pgid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("harness group %d remains after sign-in: %v", pgid, err)
	}
	if _, err := StartLogin(t.Context(), Codex); err != nil {
		t.Fatalf("provider was not released after a confirmed stop: %v", err)
	}
}
