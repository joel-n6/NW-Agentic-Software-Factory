//go:build !darwin && !linux

package github

import "os/exec"

func configureVerifierProcess(cmd *exec.Cmd) {
	// Release archive verification is not qualified on this platform. The
	// staging preflight refuses it before a verifier process can start.
}
