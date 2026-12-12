//go:build !darwin || !cgo

package brokervault

import (
	"context"
	"errors"
	"os"
)

var errUnsupported = errors.New("the credential broker requires a native macOS build with Keychain support")

func Read() ([]byte, error) { return nil, errUnsupported }

func ReadSystem() ([]byte, error) { return nil, errUnsupported }

func Enroll(context.Context) error { return errUnsupported }

func EnrollSystem([]byte) error { return errUnsupported }

func CheckFilesystemACL(string, bool) error { return errUnsupported }

func CheckPrivateBrokerFileACL(*os.File) bool { return false }

func RemoveSystem() error { return errUnsupported }

func ReplaceSystem([]byte) error { return errUnsupported }
