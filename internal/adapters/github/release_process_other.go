//go:build !darwin && !linux

package github

import (
	"errors"
	"os/exec"
)

func configureVerifierProcess(cmd *exec.Cmd) {
	// Release archive verification is not qualified on this platform. The
	// staging preflight refuses it before a verifier process can start.
}

func stopVerifierGroupAfterWait(*exec.Cmd) error {
	return errors.New("release verifier process isolation is unsupported on this platform")
}
