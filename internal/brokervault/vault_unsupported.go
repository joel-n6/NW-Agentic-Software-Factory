//go:build !darwin || !cgo

package brokervault

import "errors"

var errUnsupported = errors.New("the credential broker requires a native macOS build with Keychain support")

func Read() ([]byte, error) { return nil, errUnsupported }

func Enroll() error { return errUnsupported }
