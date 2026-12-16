//go:build !darwin || !cgo

package main

import "crypto/ed25519"

func useKey(bool, func(ed25519.PrivateKey) error) error { return errHold }
