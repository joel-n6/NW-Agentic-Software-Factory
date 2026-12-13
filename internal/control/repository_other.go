//go:build !darwin

package control

import (
	"os"
	"syscall"
)

func stableDirectory(*os.File, *syscall.Stat_t) (string, error) { return "", nil }
