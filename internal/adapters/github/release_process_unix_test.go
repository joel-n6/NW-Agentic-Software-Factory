//go:build darwin || linux

package github

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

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
	if err := runVerifierCommand(cmd); err == nil {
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
