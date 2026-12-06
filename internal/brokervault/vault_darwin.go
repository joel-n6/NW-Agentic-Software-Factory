//go:build darwin && cgo

// Package brokervault owns the factory broker's macOS Keychain credential.
package brokervault

/*
#cgo CFLAGS: -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include "vault_darwin.h"
*/
import "C"

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func vaultStatus(status C.int) error {
	switch status {
	case C.BROKER_VAULT_OK:
		return nil
	case C.BROKER_VAULT_SIGNATURE:
		return errors.New("credential broker requires its hardened macOS code signature")
	case C.BROKER_VAULT_POLICY:
		return errors.New("provider Keychain access policy differs from the broker identity; retire the old item and enroll again")
	default:
		return errors.New("provider Keychain is locked or unavailable, or the broker key is missing")
	}
}

// Read retrieves the provider key in broker memory. The caller clears the
// returned byte slice once it has finished using it.
func Read() ([]byte, error) {
	var size C.UInt32
	key := make([]byte, C.BROKER_KEY_MAX_BYTES)
	status := C.broker_vault_read(0, (*C.uchar)(&key[0]), &size)
	if err := vaultStatus(status); err != nil {
		clear(key)
		return nil, err
	}
	key = key[:int(size)]
	if !validKey(key) {
		clear(key)
		return nil, errors.New("Keychain item is not an OpenAI-issued key")
	}
	return key, nil
}

// Enroll reads the key once at a hidden host terminal, then verifies Keychain
// readback under exactly the access policy used for unattended broker runs.
func Enroll() error {
	key, err := terminalKey()
	if err != nil {
		return err
	}
	defer clear(key)
	if !validKey(key) {
		return errors.New("enter an OpenAI-issued API key")
	}
	status := C.broker_vault_enroll(0, (*C.uchar)(&key[0]), C.UInt32(len(key)))
	if status != C.BROKER_VAULT_DUPLICATE {
		if err := vaultStatus(status); err != nil {
			return err
		}
	}
	stored, err := Read()
	if err != nil {
		return err
	}
	defer clear(stored)
	if subtle.ConstantTimeCompare(stored, key) != 1 {
		return errors.New("a different broker key is already enrolled; retire it before replacing it")
	}
	return nil
}

func terminalKey() (key []byte, result error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, errors.New("credential enrollment requires a private terminal")
	}
	defer tty.Close()
	fd := int(tty.Fd())
	previous, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		return nil, errors.New("credential enrollment requires a private terminal")
	}
	hidden := *previous
	hidden.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	hidden.Cc[unix.VMIN], hidden.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETAF, &hidden); err != nil {
		return nil, errors.New("could not disable terminal echo")
	}
	defer func() {
		if err := unix.IoctlSetTermios(fd, unix.TIOCSETAF, previous); err != nil {
			clear(key)
			key = nil
			result = errors.New("could not restore terminal settings")
		}
		_, _ = fmt.Fprintln(tty)
	}()
	if _, err := fmt.Fprint(tty, "OpenAI gateway key (hidden): "); err != nil {
		return nil, errors.New("credential terminal unavailable")
	}
	buffer := make([]byte, 0, C.BROKER_KEY_MAX_BYTES)
	defer func() {
		if result != nil {
			clear(buffer[:cap(buffer)])
		}
	}()
	var input [1]byte
	defer clear(input[:])
	for {
		if _, err := io.ReadFull(tty, input[:]); err != nil {
			return nil, errors.New("credential terminal unavailable")
		}
		switch input[0] {
		case '\r', '\n':
			return buffer, nil
		case 3, 4:
			return nil, errors.New("credential enrollment cancelled")
		case 8, 127:
			if len(buffer) > 0 {
				buffer[len(buffer)-1] = 0
				buffer = buffer[:len(buffer)-1]
			}
		default:
			if len(buffer) == cap(buffer) {
				return nil, errors.New("credential exceeds maximum length")
			}
			buffer = append(buffer, input[0])
		}
	}
}
