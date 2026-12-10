//go:build darwin || linux

package github

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// A replacement FIFO must not block the verifier between Lstat and f.Stat.
func openCandidateDescriptor(root *os.Root, name string) (*os.File, error) {
	if name == "." || name == ".." || filepath.Base(name) != name {
		return nil, os.ErrInvalid
	}
	directory, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	fd, err := unix.Openat(int(directory.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
