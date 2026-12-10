//go:build !darwin && !linux

package subscription

import "os/exec"

func configureLoginProcess(*exec.Cmd) bool { return false }
