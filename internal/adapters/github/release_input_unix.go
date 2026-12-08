//go:build darwin || linux

package github

import (
	"os"
	"syscall"
)

// A replacement FIFO must not block the verifier between Lstat and f.Stat.
func openCandidateDescriptor(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}
