//go:build !darwin || !cgo

// Package apfs reads a stable identity from an open macOS directory.
package apfs

import "os"

func Digest(*os.Root) (string, error) { return "", os.ErrInvalid }
