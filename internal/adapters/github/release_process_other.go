//go:build !darwin && !linux

package github

import (
	"context"
	"errors"
	"os/exec"
)

func configureVerifierProcess(cmd *exec.Cmd) {
	// Release archive verification is not qualified on this platform. The
	// staging preflight refuses it before a verifier process can start.
}

func runVerifierProcess(context.Context, *exec.Cmd) error {
	return errors.New("release verifier process isolation is unsupported on this platform")
}
