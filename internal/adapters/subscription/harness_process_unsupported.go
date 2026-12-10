//go:build !darwin && !linux

package subscription

import "os/exec"

func configureHarnessProcess(*exec.Cmd) bool { return false }

func harnessGroupAlive(int) bool { return false }

func stopHarnessGroup(int) {}
