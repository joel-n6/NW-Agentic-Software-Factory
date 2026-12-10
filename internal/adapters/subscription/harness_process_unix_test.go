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
	// In the login case the status readback answers at once, so only the
	// login launcher starts the child.
	answer := ""
	if login {
		answer = `case "$*" in *status) echo 'Not logged in'; exit 1 ;; esac
`
	}
	harness(t, "codex", answer+`(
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
		result, err = StartLogin(ctx, Codex, SignedOut)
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
		// The harness reports a sign-in only once its login child finishes.
		harness(t, "codex", `case "$*" in -c*status) if [ -e "`+done+`" ]; then echo 'Logged in using ChatGPT'; exit 0; else echo 'Not logged in'; exit 1; fi ;; *status) echo 'Not logged in'; exit 1 ;; esac
(
	echo ready > "`+ready+`"
	while [ ! -e "`+release+`" ]; do /bin/sleep 0.01; done
	echo finished > "`+done+`"
) &
exit 0`)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		result, err := StartLogin(ctx, Codex, SignedOut)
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
		if _, err := StartLogin(ctx, Codex, SignedOut); err != ErrBusy {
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
	result, err := StartLogin(t.Context(), Codex, SignedOut)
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
	again, err := StartLogin(t.Context(), Codex, SignedOut)
	if err != nil {
		t.Fatalf("provider was not released after a confirmed stop: %v", err)
	}
	// Let that sign-in finish so the provider is free for the next test.
	<-again
}

// A browser the desktop opener started can stay in the harness group after a
// successful login. The sign-in completes on the harness's confirmation and
// leaves that browser running.
func TestConfirmedSignInLeavesALingeringBrowserAlone(t *testing.T) {
	confirmInterval = 20 * time.Millisecond
	t.Cleanup(func() { confirmInterval = time.Second })
	dir := t.TempDir()
	browser, signedIn := filepath.Join(dir, "browser"), filepath.Join(dir, "signed-in")
	harness(t, "codex", `case "$*" in -c*status) if [ -e "`+signedIn+`" ]; then echo 'Logged in using ChatGPT'; exit 0; else echo 'Not logged in'; exit 1; fi ;; *status) echo 'Not logged in'; exit 1 ;; esac
( echo $$ > /dev/null; /bin/sleep 30 & echo $! > "`+browser+`"; wait ) &
while [ ! -s "`+browser+`" ]; do /bin/sleep 0.01; done
echo yes > "`+signedIn+`"
exit 0`)
	result, err := StartLogin(t.Context(), Codex, SignedOut)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-result:
		if state != "ready" {
			t.Fatalf("state %q", state)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sign-in stayed pending while a browser held the harness group")
	}
	data, err := os.ReadFile(browser)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscan(string(data), &pid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("browser stand-in was stopped after a confirmed sign-in: %v", err)
	}
}

// A login child can close the descriptors it inherited and keep running.
// The sign-in stays open until the harness confirms it, and the child is not
// stopped early.
func TestLoginChildThatClosesItsDescriptorsIsNotStoppedEarly(t *testing.T) {
	confirmInterval = 20 * time.Millisecond
	t.Cleanup(func() { confirmInterval = time.Second })
	dir := t.TempDir()
	release, done, child := filepath.Join(dir, "release"), filepath.Join(dir, "done"), filepath.Join(dir, "child")
	harness(t, "codex", `case "$*" in -c*status) if [ -e "`+done+`" ]; then echo 'Logged in using ChatGPT'; exit 0; else echo 'Not logged in'; exit 1; fi ;; *status) echo 'Not logged in'; exit 1 ;; esac
( exec 3>&- </dev/null >/dev/null 2>&1; echo $$ > "`+child+`"
  while [ ! -e "`+release+`" ]; do /bin/sleep 0.01; done; echo yes > "`+done+`" ) &
exit 0`)
	result, err := StartLogin(t.Context(), Codex, SignedOut)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	select {
	case state := <-result:
		t.Fatalf("sign-in ended as %q while a child without the pipe was signing in", state)
	default:
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-result:
		if state != "ready" {
			t.Fatalf("state %q", state)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sign-in did not finish")
	}
}

// When a sign-in replaces an existing credential, no status readback is taken
// as the new sign-in, while the launcher's child runs or afterwards.
func TestReplacementIsNotConfirmedByTheOldSignIn(t *testing.T) {
	confirmInterval = 20 * time.Millisecond
	t.Cleanup(func() { confirmInterval = time.Second })
	dir := t.TempDir()
	release := filepath.Join(dir, "release")
	harness(t, "codex", `case "$*" in *status) echo 'Logged in using ChatGPT'; exit 0 ;; esac
( while [ ! -e "`+release+`" ]; do /bin/sleep 0.01; done ) &
exit 0`)
	result, err := StartLogin(t.Context(), Codex, SignedIn)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	select {
	case state := <-result:
		t.Fatalf("replacement reported %q from the earlier sign-in", state)
	default:
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The harness still reads signed in, but that cannot be told apart from
	// the earlier sign-in, so the replacement ends unconfirmed.
	if state := <-result; state != Unconfirmed {
		t.Fatalf("state %q", state)
	}
}

// A replacement stays supervised, and the provider reserved, while a login
// child that closed the tracking descriptor is still running.
func TestReplacementWaitsForAChildThatClosedThePipe(t *testing.T) {
	confirmInterval = 20 * time.Millisecond
	t.Cleanup(func() { confirmInterval = time.Second })
	dir := t.TempDir()
	release := filepath.Join(dir, "release")
	harness(t, "codex", `case "$*" in *status) echo 'Logged in using ChatGPT'; exit 0 ;; esac
( exec 3>&-; while [ ! -e "`+release+`" ]; do /bin/sleep 0.01; done ) &
exit 0`)
	result, err := StartLogin(t.Context(), Codex, SignedIn)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	select {
	case state := <-result:
		t.Fatalf("replacement ended as %q while its child still ran", state)
	default:
	}
	if _, err := StartLogin(t.Context(), Codex, SignedIn); !errors.Is(err, ErrBusy) {
		t.Fatalf("second sign-in alongside the running child: %v", err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != Unconfirmed {
		t.Fatalf("state %q", state)
	}
}
