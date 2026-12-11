//go:build darwin || linux

package subscription

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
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
		result, err = reserveAndStart(ctx, Codex, SignedOut)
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
		result, err := reserveAndStart(ctx, Codex, SignedOut)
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
		if _, err := reserveAndStart(ctx, Codex, SignedOut); err != ErrBusy {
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
	result, err := reserveAndStart(t.Context(), Codex, SignedOut)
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
	again, err := reserveAndStart(t.Context(), Codex, SignedOut)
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
	result, err := reserveAndStart(t.Context(), Codex, SignedOut)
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
	result, err := reserveAndStart(t.Context(), Codex, SignedOut)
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
	result, err := reserveAndStart(t.Context(), Codex, SignedIn)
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
	result, err := reserveAndStart(t.Context(), Codex, SignedIn)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	select {
	case state := <-result:
		t.Fatalf("replacement ended as %q while its child still ran", state)
	default:
	}
	if _, err := reserveAndStart(t.Context(), Codex, SignedIn); !errors.Is(err, ErrBusy) {
		t.Fatalf("second sign-in alongside the running child: %v", err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != Unconfirmed {
		t.Fatalf("state %q", state)
	}
}

// TestHoldProfileHelper runs in a child process for
// TestProfileReservationSpansConsoles and holds a profile lock until its
// standard input closes.
func TestHoldProfileHelper(t *testing.T) {
	directory := os.Getenv("SUBSCRIPTION_TEST_HOLD_PROFILE")
	if directory == "" {
		t.Skip("helper process only")
	}
	lock, err := lockProfile(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	os.Stdout.WriteString("locked\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// Another console holding the same vendor profile keeps this one from
// reserving it, before any status check, and the provider is free again once
// that console lets go.
func TestProfileReservationSpansConsoles(t *testing.T) {
	harness(t, "codex", `exit 1`)
	directory, ok := profileDirectory(Codex)
	if !ok {
		t.Fatal("no profile directory")
	}
	other := exec.Command(os.Args[0], "-test.run=^TestHoldProfileHelper$")
	other.Env = append(os.Environ(), "SUBSCRIPTION_TEST_HOLD_PROFILE="+directory)
	stdin, err := other.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := other.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	ready := make([]byte, len("locked\n"))
	if _, err := io.ReadFull(stdout, ready); err != nil || string(ready) != "locked\n" {
		t.Fatalf("helper did not lock the profile: %q %v", ready, err)
	}
	for range 2 {
		if _, err := Reserve(Codex); !errors.Is(err, ErrBusy) {
			t.Fatalf("reservation while another console holds the profile: %v", err)
		}
	}
	_ = stdin.Close()
	_, _ = io.Copy(io.Discard, stdout)
	if err := other.Wait(); err != nil {
		t.Fatal(err)
	}
	reservation, err := Reserve(Codex)
	if err != nil {
		t.Fatalf("reservation after the other console let go: %v", err)
	}
	if _, err := Reserve(Codex); !errors.Is(err, ErrBusy) {
		t.Fatalf("second reservation in this console: %v", err)
	}
	reservation.Release()
	reservation.Release()
	again, err := Reserve(Codex)
	if err != nil {
		t.Fatalf("reservation after release: %v", err)
	}
	again.Release()
}

// A launch waits for a status readback already in flight and then checks the
// stop guard again, so a readback that could not confirm its harness stopped
// keeps a reservation taken before it from launching.
func TestLaunchWaitsForStatusReadbacksInFlight(t *testing.T) {
	dir := t.TempDir()
	gate, launched := filepath.Join(dir, "gate"), filepath.Join(dir, "launched")
	harness(t, "codex", `case "$*" in *status) while [ ! -e "`+gate+`" ]; do /bin/sleep 0.01; done; echo 'Not logged in'; exit 1 ;; esac
echo > "`+launched+`"`)
	t.Cleanup(func() { stuck.Delete(Codex) })
	reservation, err := Reserve(Codex)
	if err != nil {
		t.Fatal(err)
	}
	probe := make(chan string, 1)
	go func() { probe <- Status(t.Context(), Codex) }()
	time.Sleep(100 * time.Millisecond)
	start := make(chan error, 1)
	go func() {
		_, err := StartLogin(t.Context(), t.Context(), reservation, SignedOut)
		start <- err
	}()
	time.Sleep(200 * time.Millisecond)
	select {
	case err := <-start:
		t.Fatalf("launch did not wait for the readback in flight: %v", err)
	default:
	}
	// Stand in for the readback finding a harness it could not stop.
	stuck.Store(Codex, true)
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	<-probe
	if err := <-start; !errors.Is(err, ErrStopUnconfirmed) {
		t.Fatalf("launch after the readback held the provider: %v", err)
	}
	if _, err := os.Stat(launched); err == nil {
		t.Fatal("the sign-in harness started")
	}
	if _, busy := pending.Load(Codex); busy {
		t.Fatal("the refused launch kept its reservation")
	}
}

// A launcher that exits with an error after handing the sign-in to a child
// that closed the tracking descriptor leaves that child supervised, and the
// provider reserved, until it exits.
func TestLauncherErrorDoesNotStopASigningInChild(t *testing.T) {
	confirmInterval = 20 * time.Millisecond
	t.Cleanup(func() { confirmInterval = time.Second })
	dir := t.TempDir()
	release, child := filepath.Join(dir, "release"), filepath.Join(dir, "child")
	harness(t, "codex", `case "$*" in *status) echo 'Not logged in'; exit 1 ;; esac
( exec 3>&-; echo $$ > /dev/null; while [ ! -e "`+release+`" ]; do /bin/sleep 0.01; done; echo done > "`+child+`" ) &
exit 7`)
	result, err := reserveAndStart(t.Context(), Codex, SignedOut)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	select {
	case state := <-result:
		t.Fatalf("sign-in ended as %q while its child still ran", state)
	default:
	}
	if _, err := reserveAndStart(t.Context(), Codex, SignedOut); !errors.Is(err, ErrBusy) {
		t.Fatalf("second sign-in alongside the running child: %v", err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != "failed" {
		t.Fatalf("state %q", state)
	}
	if data, err := os.ReadFile(child); err != nil || string(data) != "done\n" {
		t.Fatalf("the child was stopped before it finished: %q %v", data, err)
	}
}

// A request that ends while its launch waits behind a status readback starts
// nothing, and gives the reservation back.
func TestAbandonedRequestDoesNotLaunch(t *testing.T) {
	dir := t.TempDir()
	gate, launched := filepath.Join(dir, "gate"), filepath.Join(dir, "launched")
	harness(t, "codex", `case "$*" in *status) while [ ! -e "`+gate+`" ]; do /bin/sleep 0.01; done; echo 'Not logged in'; exit 1 ;; esac
echo > "`+launched+`"`)
	reservation, err := Reserve(Codex)
	if err != nil {
		t.Fatal(err)
	}
	probe := make(chan string, 1)
	go func() { probe <- Status(t.Context(), Codex) }()
	time.Sleep(100 * time.Millisecond)
	request, abandon := context.WithCancel(t.Context())
	start := make(chan error, 1)
	go func() {
		_, err := StartLogin(t.Context(), request, reservation, SignedIn)
		start <- err
	}()
	time.Sleep(200 * time.Millisecond)
	abandon()
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	<-probe
	if err := <-start; !errors.Is(err, ErrAbandoned) {
		t.Fatalf("launch after the request ended: %v", err)
	}
	if _, err := os.Stat(launched); err == nil {
		t.Fatal("the sign-in harness started")
	}
	again, err := Reserve(Codex)
	if err != nil {
		t.Fatalf("abandoned launch kept the reservation: %v", err)
	}
	again.Release()
}

// A sign-in whose harness could not be confirmed stopped keeps the profile
// lock, so another console cannot start a sign-in beside it.
func TestUnconfirmedStopKeepsTheProfileLock(t *testing.T) {
	confirmInterval = 20 * time.Millisecond
	t.Cleanup(func() { confirmInterval = time.Second; stuck.Delete(Codex) })
	harness(t, "codex", `case "$*" in *status) echo 'Not logged in'; exit 1 ;; esac
( exec 3>&-; while :; do /bin/sleep 0.05; done ) &
exit 0`)
	directory, _ := profileDirectory(Codex)
	result, err := reserveAndStart(t.Context(), Codex, SignedOut)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	// Stand in for a readback that could not confirm a harness stopped.
	stuck.Store(Codex, true)
	if state := <-result; state != StopUnconfirmed {
		t.Fatalf("state %q", state)
	}
	// The retained lock must survive collection of the sign-in's goroutine.
	runtime.GC()
	runtime.GC()
	if lock, err := lockProfile(directory); !errors.Is(err, ErrBusy) {
		if lock != nil {
			lock.Close()
		}
		t.Fatalf("another console could lock the profile: %v", err)
	}
	if _, busy := pending.Load(Codex); busy {
		t.Fatal("the provider stayed pending in this console")
	}
}

// A launcher that fails after its child completes a new sign-in, for a
// harness signed out beforehand, reports the sign-in once every process has
// exited.
func TestLauncherErrorAfterANewSignInIsConfirmed(t *testing.T) {
	confirmInterval = 20 * time.Millisecond
	t.Cleanup(func() { confirmInterval = time.Second })
	dir := t.TempDir()
	signedIn := filepath.Join(dir, "signed-in")
	harness(t, "codex", `case "$*" in -c*status) if [ -e "`+signedIn+`" ]; then echo 'Logged in using ChatGPT'; exit 0; else echo 'Not logged in'; exit 1; fi ;; *status) echo 'Not logged in'; exit 1 ;; esac
( exec 3>&-; /bin/sleep 0.2; echo > "`+signedIn+`" ) &
exit 7`)
	result, err := reserveAndStart(t.Context(), Codex, SignedOut)
	if err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != "ready" {
		t.Fatalf("state %q", state)
	}
	// A replacement with the same launcher failure stays unconfirmed.
	if err := os.Remove(signedIn); err != nil {
		t.Fatal(err)
	}
	if result, err = reserveAndStart(t.Context(), Codex, SignedIn); err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != "failed" {
		t.Fatalf("replacement state %q", state)
	}
}

// A status readback during a reservation that cannot confirm its harness
// stopped keeps the profile lock when the reservation is released, so another
// console cannot start beside that harness.
func TestReservationKeepsTheLockWhenItsReadbackStopIsUnconfirmed(t *testing.T) {
	harness(t, "codex", `exit 1`)
	t.Cleanup(func() { stuck.Delete(Codex) })
	directory, _ := profileDirectory(Codex)
	reservation, err := Reserve(Codex)
	if err != nil {
		t.Fatal(err)
	}
	// Stand in for the server's readback finding a harness it could not stop.
	stuck.Store(Codex, true)
	reservation.Release()
	runtime.GC()
	runtime.GC()
	if lock, err := lockProfile(directory); !errors.Is(err, ErrBusy) {
		if lock != nil {
			lock.Close()
		}
		t.Fatalf("another console could lock the profile: %v", err)
	}
	if _, err := Reserve(Codex); !errors.Is(err, ErrStopUnconfirmed) {
		t.Fatalf("this console: %v", err)
	}
}

// Releasing a reservation waits for a status readback in flight, so a
// readback that then cannot confirm its harness stopped still keeps the
// profile lock.
func TestReleaseWaitsForStatusReadbacksInFlight(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	harness(t, "codex", `while [ ! -e "`+gate+`" ]; do /bin/sleep 0.01; done; echo 'Not logged in'; exit 1`)
	t.Cleanup(func() { stuck.Delete(Codex) })
	directory, _ := profileDirectory(Codex)
	reservation, err := Reserve(Codex)
	if err != nil {
		t.Fatal(err)
	}
	probe := make(chan string, 1)
	go func() { probe <- Status(t.Context(), Codex) }()
	time.Sleep(100 * time.Millisecond)
	released := make(chan struct{})
	go func() {
		reservation.Release()
		close(released)
	}()
	time.Sleep(200 * time.Millisecond)
	select {
	case <-released:
		t.Fatal("release did not wait for the readback in flight")
	default:
	}
	// Stand in for the readback finding a harness it could not stop.
	stuck.Store(Codex, true)
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	<-probe
	<-released
	runtime.GC()
	if lock, err := lockProfile(directory); !errors.Is(err, ErrBusy) {
		if lock != nil {
			lock.Close()
		}
		t.Fatalf("another console could lock the profile: %v", err)
	}
}

// A status readback still running when a sign-in ends, which then cannot
// confirm its harness stopped, makes the sign-in's outcome stop-unconfirmed
// as well as keeping the profile locked.
func TestLateUnconfirmedReadbackDecidesTheOutcome(t *testing.T) {
	confirmInterval = 20 * time.Millisecond
	t.Cleanup(func() { confirmInterval = time.Second; stuck.Delete(Codex) })
	dir := t.TempDir()
	gate, signedIn, probing := filepath.Join(dir, "gate"), filepath.Join(dir, "signed-in"), filepath.Join(dir, "probing")
	// Status readbacks answer at once, except one marked by the probing file,
	// which waits for the gate.
	harness(t, "codex", `case "$*" in -c*status) if [ -e "`+probing+`" ]; then /bin/rm -f "`+probing+`"; while [ ! -e "`+gate+`" ]; do /bin/sleep 0.01; done; fi
  if [ -e "`+signedIn+`" ]; then echo 'Logged in using ChatGPT'; exit 0; else echo 'Not logged in'; exit 1; fi ;;
*status) echo 'Not logged in'; exit 1 ;; esac
while [ ! -e "`+gate+`.login" ]; do /bin/sleep 0.01; done
echo > "`+signedIn+`"`)
	directory, _ := profileDirectory(Codex)
	result, err := reserveAndStart(t.Context(), Codex, SignedOut)
	if err != nil {
		t.Fatal(err)
	}
	// Start a Settings readback that will still be running when the sign-in
	// is confirmed.
	if err := os.WriteFile(probing, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	probe := make(chan string, 1)
	go func() { probe <- Status(t.Context(), Codex) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(probing); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("readback did not start")
		}
	}
	if err := os.WriteFile(gate+".login", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	select {
	case state := <-result:
		t.Fatalf("outcome %q reported before the readback in flight finished", state)
	default:
	}
	// Stand in for the readback finding a harness it could not stop.
	stuck.Store(Codex, true)
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	<-probe
	if state := <-result; state != StopUnconfirmed {
		t.Fatalf("outcome %q", state)
	}
	runtime.GC()
	if lock, err := lockProfile(directory); !errors.Is(err, ErrBusy) {
		if lock != nil {
			lock.Close()
		}
		t.Fatalf("another console could lock the profile: %v", err)
	}
}

// Claude Code can still write its plaintext credential file after its status
// reports a subscription. A confirmed Claude sign-in is not reported ready,
// and so its file check cannot be acknowledged, until every process in its
// group has exited, and a writer still running at the time limit is stopped.
func TestConfirmedClaudeSignInWaitsForCredentialWriters(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Claude sign-in runs only on macOS")
	}
	confirmInterval = 20 * time.Millisecond
	t.Cleanup(func() { confirmInterval = time.Second })
	dir := t.TempDir()
	signedIn, wrote, writer := filepath.Join(dir, "signed-in"), filepath.Join(dir, "wrote"), filepath.Join(dir, "writer")
	login := func(linger string) string {
		return `if [ "$2" != login ]; then if [ -e "` + signedIn + `" ]; then echo '{"loggedIn":true,"authMethod":"claude.ai"}'; else echo '{"loggedIn":false}'; exit 1; fi; exit 0; fi
( exec 3>&- </dev/null >/dev/null 2>&1; ` + linger + ` ) &
echo $! > "` + writer + `"
echo yes > "` + signedIn + `"
exit 0`
	}

	harness(t, "claude", login(`/bin/sleep 0.5; echo yes > "`+wrote+`"`))
	result, err := reserveAndStart(t.Context(), Claude, SignedOut)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-result:
		if state != "ready" {
			t.Fatalf("state %q", state)
		}
		if _, err := os.Stat(wrote); err != nil {
			t.Fatal("sign-in was reported ready while a credential writer was still running")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sign-in did not finish after its writer exited")
	}

	for _, name := range []string{signedIn, wrote, writer} {
		_ = os.Remove(name)
	}
	harness(t, "claude", login(`/bin/sleep 30`))
	short, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer stop()
	if result, err = reserveAndStart(short, Claude, SignedOut); err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-result:
		// The writer was stopped at the time limit, so nothing read the
		// sign-in after it.
		if state != Unconfirmed {
			t.Fatalf("state %q", state)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a lingering writer kept the sign-in open past its time limit")
	}
	data, err := os.ReadFile(writer)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscan(string(data), &pid); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("a writer still running at the time limit was left running: %v", err)
	}

	// A writer that signs the harness out after the confirmation decides
	// the outcome.
	for _, name := range []string{signedIn, wrote, writer} {
		_ = os.Remove(name)
	}
	harness(t, "claude", login(`/bin/sleep 0.5; /bin/rm -f "`+signedIn+`"`))
	if result, err = reserveAndStart(t.Context(), Claude, SignedOut); err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-result:
		if state != Unconfirmed {
			t.Fatalf("sign-in undone by a late writer was reported %q", state)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sign-in did not finish after its writer exited")
	}
}

// Without a working process listing, the console could never see a harness
// group empty, so a replacement would keep the provider reserved until its
// time limit. No sign-in launches at all in that case.
func TestSignInRefusedWhenProcessInspectionFails(t *testing.T) {
	launched := filepath.Join(t.TempDir(), "launched")
	harness(t, "codex", `case "$*" in *status) echo 'Logged in using ChatGPT' ;; *) echo yes > "`+launched+`" ;; esac`)
	if !inspectable(t.Context()) {
		t.Fatal("process inspection unavailable on this host before the fault was injected")
	}
	for _, broken := range []string{filepath.Join(t.TempDir(), "missing-pgrep"), "/usr/bin/false"} {
		pgrepPath = broken
		start := time.Now()
		_, err := reserveAndStart(t.Context(), Codex, SignedIn)
		pgrepPath = "/usr/bin/pgrep"
		if !errors.Is(err, ErrInspectionUnavailable) {
			t.Fatalf("%s: sign-in started without process inspection: %v", broken, err)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("%s: refusal took %s", broken, time.Since(start))
		}
		if _, err := os.Stat(launched); err == nil {
			t.Fatalf("%s: the harness launched", broken)
		}
	}
	// A listing that stalls is bounded, and ends with the request.
	stalled := filepath.Join(t.TempDir(), "stalled-pgrep")
	if err := os.WriteFile(stalled, []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	pgrepPath = stalled
	t.Cleanup(func() { pgrepPath = "/usr/bin/pgrep" })
	start := time.Now()
	if _, err := reserveAndStart(t.Context(), Codex, SignedIn); !errors.Is(err, ErrInspectionUnavailable) {
		t.Fatalf("stalled listing: %v", err)
	}
	if elapsed := time.Since(start); elapsed > inspectTimeout+2*time.Second {
		t.Fatalf("stalled listing held the sign-in for %s", elapsed)
	}
	reservation, err := Reserve(Codex)
	if err != nil {
		t.Fatal(err)
	}
	request, abandon := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, abandon)
	start = time.Now()
	if _, err := StartLogin(t.Context(), request, reservation, SignedIn); !errors.Is(err, ErrAbandoned) {
		t.Fatalf("abandoned request during a stalled listing: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("an abandoned request waited %s for the listing", elapsed)
	}
	pgrepPath = "/usr/bin/pgrep"
	if _, err := os.Stat(launched); err == nil {
		t.Fatal("the harness launched")
	}
	// The provider is not left reserved after the refusal.
	reservation, err = Reserve(Codex)
	if err != nil {
		t.Fatalf("provider stayed reserved after the refusal: %v", err)
	}
	reservation.Release()
}

// On Linux an orphan that nothing reaps stays listed in its group as a
// zombie. It cannot run, so it does not keep a sign-in open; a process whose
// state cannot be read, or that still has a live thread, still does.
func TestUnreapedGroupMembersCountAsExited(t *testing.T) {
	proc := t.TempDir()
	// stat writes a /proc/<pid>/stat record with the given command name,
	// state (field 3) and thread count (field 20).
	write := func(pid, name, state, threads string) {
		fields := []string{pid, "(" + name + ")", state}
		for field := 4; field < 20; field++ {
			fields = append(fields, "0")
		}
		fields = append(fields, threads, "0", "0")
		if err := os.MkdirAll(filepath.Join(proc, pid), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proc, pid, "stat"), []byte(strings.Join(fields, " ")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("101", "codex (helper) Z", "Z", "1")
	write("102", "codex", "S", "1")
	write("103", "sh", "Z", "1")
	if err := os.MkdirAll(filepath.Join(proc, "104", "stat"), 0o700); err != nil {
		t.Fatal(err)
	}
	write("106", "helper", "Z", "2") // a thread still runs
	if err := os.MkdirAll(filepath.Join(proc, "108"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proc, "108", "stat"), []byte("108 (sh) Z"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pgrep := filepath.Join(dir, "pgrep")
	// Each listing prints the next line of the script's input file.
	listings := filepath.Join(dir, "listings")
	count := filepath.Join(dir, "count")
	if err := os.WriteFile(pgrep, []byte(`#!/bin/sh
n=$(/bin/cat '`+count+`' 2>/dev/null || echo 0); n=$((n + 1)); echo $n > '`+count+`'
/usr/bin/sed -n "${n}p" '`+listings+`'
`), 0o700); err != nil {
		t.Fatal(err)
	}
	saved := [3]any{procRoot, zombiesListed, pgrepPath}
	procRoot, zombiesListed, pgrepPath = proc, true, pgrep
	fakeProcMount(t, proc, "rw")
	t.Cleanup(func() {
		procRoot, zombiesListed, pgrepPath = saved[0].(string), saved[1].(bool), saved[2].(string)
	})
	for _, test := range []struct {
		listings string
		ended    bool
	}{
		// The guardian, two zombies, and one gone since it was listed.
		{"100 101 103 105\n", true},
		{"100\n", true},
		// A sleeping member is still running.
		{"100 101 102\n100 101 102\n", false},
		// An unreadable state is not proof of exit.
		{"100 104\n100 104\n", false},
		// Nor is a malformed listing entry.
		{"100 103)\n100 103)\n", false},
		// A zombie leader with a live thread is still running.
		{"100 106\n100 106\n", false},
		// A record too short to show the thread count is not proof.
		{"100 108\n", false},
	} {
		if err := os.WriteFile(listings, []byte(test.listings), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(count)
		if got := onlyExited(t.Context(), "100", "100"); got != test.ended {
			t.Errorf("listings %q: ended %v, want %v", test.listings, got, test.ended)
		}
	}
	// Where /proc hides other users' processes, a running member may be
	// missing from the listing, so no listing counts as ended but an empty one.
	if err := os.WriteFile(listings, []byte("100 101\n100 101\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, options := range []string{"rw,hidepid=2", "rw,hidepid=invisible"} {
		fakeProcMount(t, proc, options)
		_ = os.Remove(count)
		if onlyExited(t.Context(), "100", "100") {
			t.Errorf("%s: a zombie counted as exited", options)
		}
	}
	fakeProcMount(t, proc, "rw,hidepid=1")
	_ = os.Remove(count)
	if !onlyExited(t.Context(), "100", "100") {
		t.Error("hidepid=1 hides no process, yet the zombie did not count as exited")
	}
	// macOS reaps orphans, so there every listed member is running.
	zombiesListed = false
	if err := os.WriteFile(listings, []byte("100 101\n100 101\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(count)
	if onlyExited(t.Context(), "100", "100") {
		t.Error("a listed member counted as exited where zombies are not expected")
	}
}

// A listing that shows only exited processes may have missed one that
// started while it was taken. The group counts as ended only after it is
// killed, which reaches the missed process too.
func TestOnlyExitedListingKillsTheGroupBeforeItCountsAsEnded(t *testing.T) {
	proc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proc, "999999"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proc, "999999", "stat"),
		[]byte("999999 (codex) Z"+strings.Repeat(" 0", 16)+" 1 0 0"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	guardianFile := filepath.Join(dir, "guardian")
	pgrep := filepath.Join(dir, "pgrep")
	// The listing names the guardian and an exited process, but not the
	// running member below.
	if err := os.WriteFile(pgrep, []byte("#!/bin/sh\necho \"$(/bin/cat '"+guardianFile+"') 999999\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	saved := [3]any{procRoot, zombiesListed, pgrepPath}
	procRoot, zombiesListed, pgrepPath = proc, true, pgrep
	fakeProcMount(t, proc, "rw")
	t.Cleanup(func() {
		procRoot, zombiesListed, pgrepPath = saved[0].(string), saved[1].(bool), saved[2].(string)
	})
	missed := exec.CommandContext(t.Context(), "/bin/sleep", "30")
	group, err := startHarness(missed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(guardianFile, []byte(strconv.Itoa(group.guardian.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if !group.drain(ctx) {
		t.Fatal("the group was not confirmed ended after it was killed")
	}
	if err := missed.Wait(); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("the missed member was not killed: %v", err)
	}
	if !group.release() {
		t.Fatal("release after the stop did not report the confirmed stop")
	}
}

// fakeProcMount records proc as a proc mount with the given super options,
// for tests that replace procRoot.
func fakeProcMount(t *testing.T, proc, options string) {
	t.Helper()
	table := filepath.Join(t.TempDir(), "mountinfo")
	line := "22 1 0:5 / " + proc + " rw,nosuid - proc proc " + options + "\n"
	if err := os.WriteFile(table, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := mountInfo
	mountInfo = table
	t.Cleanup(func() { mountInfo = saved })
}
