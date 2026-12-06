//go:build !darwin || !cgo

package brokervault

import "os"

func GrantBrokerSocketTraversal(*os.File, uint32) error { return errUnsupported }

func CheckBrokerSocketTraversal(*os.File, uint32) bool { return false }
