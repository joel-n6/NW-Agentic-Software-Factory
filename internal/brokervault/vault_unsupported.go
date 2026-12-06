//go:build !darwin || !cgo

package brokervault

import (
	"context"
	"errors"
)

var errUnsupported = errors.New("the credential broker requires a native macOS build with Keychain support")

func Read() ([]byte, error) { return nil, errUnsupported }

func Enroll(context.Context) error { return errUnsupported }

func CheckFilesystemACL(string, bool) error { return errUnsupported }
