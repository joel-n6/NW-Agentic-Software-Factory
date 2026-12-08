package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"
)

const readinessWorkerWindow = 2 * time.Second

// Keep a stalled Security.framework read out of the long-lived broker. The
// child returns one status byte, never the credential or its digest.
func boundedReadinessWorker(ctx context.Context) ([]byte, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, errors.New("Keychain readiness cannot be confirmed")
	}
	return runReadinessChild(ctx, executable, []string{"readiness-worker"}, readinessWorkerWindow)
}

func runReadinessChild(parent context.Context, executable string, args []string, window time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, window)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Stdin = nil
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	var response bytes.Buffer
	cmd.Stdout = &response
	if err := cmd.Run(); err != nil || ctx.Err() != nil || !bytes.Equal(response.Bytes(), []byte{1}) {
		return nil, errors.New("Keychain readiness cannot be confirmed")
	}
	return []byte{1}, nil
}
