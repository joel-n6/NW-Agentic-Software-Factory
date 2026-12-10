//go:build !darwin && !linux

package subscription

import "os/exec"

func configureHarnessProcess(*exec.Cmd) bool { return false }
