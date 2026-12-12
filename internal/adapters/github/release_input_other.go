//go:build !darwin && !linux

package github

import "os"

func openCandidateDescriptor(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
