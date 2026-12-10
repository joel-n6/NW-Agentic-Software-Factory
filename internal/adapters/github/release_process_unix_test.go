//go:build darwin || linux

package github

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

type verifierPIDWriter chan string

func (w verifierPIDWriter) Write(data []byte) (int, error) {
	select {
	case w <- string(data):
	default:
	}
	return len(data), nil
}

func TestVerifierPipeHoldingHelperProcess(t *testing.T) {
	if os.Getenv("NWAF_VERIFIER_PIPE_HELPER") != "1" {
		t.Skip("subprocess fixture")
	}
	child := exec.Command("/bin/sleep", "30")
	child.Stdout = os.Stdout // Explicitly retain the verifier's stdout pipe.
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(os.Stdout, "%d %d\n", os.Getpid(), child.Process.Pid)
	os.Exit(0) // Leave the child alive for the parent verifier to stop.
}

func TestVerifierCancellationAfterLeaderExitStopsPipeHelper(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestVerifierPipeHoldingHelperProcess$")
	cmd.Env = []string{"NWAF_VERIFIER_PIPE_HELPER=1"}
	configureVerifierProcess(cmd)
	cmd.WaitDelay = 3 * time.Second
	pids := make(verifierPIDWriter, 1)
	cmd.Stdout = pids
	done := make(chan error, 1)
	go func() { done <- runVerifierCommand(ctx, cmd) }()
	var leaderPID, pid string
	select {
	case raw := <-pids:
		fields := strings.Fields(raw)
		if len(fields) != 2 {
			t.Fatalf("invalid verifier/helper PIDs %q", raw)
		}
		leaderPID, pid = fields[0], fields[1]
	case <-time.After(2 * time.Second):
		t.Fatal("verifier never started helper")
	}
	if _, err := strconv.Atoi(pid); err != nil {
		t.Fatalf("invalid helper PID %q", pid)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		state, err := exec.Command("/bin/ps", "-o", "state=", "-p", leaderPID).Output()
		var gone *exec.ExitError
		if (errors.As(err, &gone) && gone.ExitCode() == 1) || strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
			break
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("verifier leader did not exit before cancellation: state %q, error %v", state, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-done:
		t.Fatalf("verifier finished before cancellation while helper held stdout: %v", err)
	default:
	}
	cancel()
	stopDeadline := time.Now().Add(2 * time.Second)
	for {
		state, err := exec.Command("/bin/ps", "-o", "state=", "-p", pid).Output()
		var gone *exec.ExitError
		if (errors.As(err, &gone) && gone.ExitCode() == 1) || strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
			break
		}
		if err != nil || time.Now().After(stopDeadline) {
			t.Fatalf("credential helper remained live after cancellation: state %q, error %v", state, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled verification succeeded")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("verifier did not finish its bounded group cleanup")
	}
}

func TestVerifierCancellationStopsCredentialHelper(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `/bin/sleep 30 & printf '%s\n' "$!"; wait`)
	configureVerifierProcess(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
	pid, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(pid))
	if err != nil || child <= 1 {
		t.Fatalf("invalid helper PID %q", pid)
	}
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Fatal("canceled verifier exited successfully")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		state, err := exec.Command("/bin/ps", "-o", "state=", "-p", strings.TrimSpace(pid)).Output()
		var gone *exec.ExitError
		if (errors.As(err, &gone) && gone.ExitCode() == 1) || strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("credential helper remained live after verifier cancellation")
}

func TestVerifierLeaderExitStopsPipeHoldingHelper(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `/bin/sleep 30 & printf '%s\n' "$!"`)
	configureVerifierProcess(cmd)
	cmd.WaitDelay = 100 * time.Millisecond
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := runVerifierCommand(ctx, cmd); err == nil {
		t.Fatal("pipe-holding helper did not interrupt the verifier")
	}
	pid := strings.TrimSpace(stdout.String())
	if _, err := strconv.Atoi(pid); err != nil {
		t.Fatalf("invalid helper PID %q", pid)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		state, err := exec.Command("/bin/ps", "-o", "state=", "-p", pid).Output()
		var gone *exec.ExitError
		if (errors.As(err, &gone) && gone.ExitCode() == 1) || strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("pipe-holding helper remained live after verifier leader exited")
}

func TestSuccessfulVerifierLeaderStopsCredentialHelperBeforeReceipt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `/bin/sleep 30 >/dev/null 2>&1 & printf '%s\n' "$!"`)
	configureVerifierProcess(cmd)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := runVerifierCommand(ctx, cmd); err != nil && !errors.Is(err, errVerifierShutdownUnconfirmed) {
		t.Fatalf("successful leader had an unexpected stop failure: %v", err)
	}
	pid := strings.TrimSpace(stdout.String())
	if _, err := strconv.Atoi(pid); err != nil {
		t.Fatalf("invalid helper PID %q", pid)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		state, err := exec.Command("/bin/ps", "-o", "state=", "-p", pid).Output()
		var gone *exec.ExitError
		if (errors.As(err, &gone) && gone.ExitCode() == 1) || strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("authenticated helper remained live after successful leader")
}

func TestVerifierLeaderWithoutHelperCanSucceed(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "exit 0")
	configureVerifierProcess(cmd)
	if err := runVerifierCommand(t.Context(), cmd); err != nil {
		t.Fatalf("ordinary verifier success was refused: %v", err)
	}
}
