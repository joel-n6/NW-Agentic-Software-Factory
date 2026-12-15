//go:build darwin && cgo

// Package brokervault owns the factory broker's macOS Keychain credential.
package brokervault

/*
#cgo factory_developer_id CFLAGS: -DFACTORY_DEVELOPER_ID
#cgo CFLAGS: -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include "vault_darwin.h"
#include <termios.h>
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// CheckFilesystemACL rejects extended filesystem permissions on broker state.
// Root-owned install ancestors may carry deny-only macOS ACLs.
func CheckFilesystemACL(path string, allowDeny bool) error {
	native := C.CString(path)
	defer C.free(unsafe.Pointer(native))
	if !C.broker_filesystem_acl_safe(native, C.bool(allowDeny)) {
		return errors.New("unsafe macOS access list on broker path")
	}
	return nil
}

// CheckPrivateBrokerFileACL verifies that the open regular file has no
// extended ACL. The caller verifies ownership and mode on the same file.
func CheckPrivateBrokerFileACL(file *os.File) bool {
	if file == nil {
		return false
	}
	conn, err := file.SyscallConn()
	if err != nil {
		return false
	}
	safe := false
	err = conn.Control(func(fd uintptr) {
		safe = bool(C.broker_private_file_acl_safe(C.int(fd)))
	})
	return err == nil && safe
}

func vaultStatus(status C.int) error {
	switch status {
	case C.BROKER_VAULT_OK:
		return nil
	case C.BROKER_VAULT_SIGNATURE:
		return errors.New("credential broker requires its hardened macOS code signature")
	case C.BROKER_VAULT_POLICY:
		return ErrAccessPolicy
	case C.BROKER_VAULT_INVALID_KEY:
		return ErrInvalidStoredKey
	default:
		return errors.New("provider Keychain is locked or unavailable, or the broker key is missing")
	}
}

// Read retrieves the provider key in broker memory. The caller clears the
// returned byte slice once it has finished using it.
func Read() ([]byte, error) {
	return read(false)
}

// ReadSystem uses only macOS System Keychain. Its application ACL must
// authorize the running broker's exact code identity.
func ReadSystem() ([]byte, error) {
	return read(true)
}

func read(system bool) ([]byte, error) {
	var size C.UInt32
	key := make([]byte, C.BROKER_KEY_MAX_BYTES)
	var status C.int
	if system {
		status = C.broker_vault_read_system((*C.uchar)(&key[0]), &size)
	} else {
		status = C.broker_vault_read(0, (*C.uchar)(&key[0]), &size)
	}
	if err := vaultStatus(status); err != nil {
		clear(key)
		return nil, err
	}
	key = key[:int(size)]
	if !validKey(key) {
		clear(key)
		return nil, ErrInvalidStoredKey
	}
	return key, nil
}

// Enroll reads the key once at a hidden host terminal, then verifies Keychain
// readback under exactly the access policy used for unattended broker runs.
func Enroll(ctx context.Context) error {
	key, err := terminalKey(ctx)
	if err != nil {
		return err
	}
	defer clear(key)
	if !validKey(key) {
		return errors.New("enter an OpenAI-issued API key")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return verifyEnrollment(key, C.broker_vault_enroll(0, (*C.uchar)(&key[0]), C.UInt32(len(key))), Read)
}

// EnrollSystem creates the broker's protected item or verifies an identical
// existing item. Administrator elevation and local peer identity are checked
// by the installed provisioner before it calls this function.
func EnrollSystem(key []byte) error {
	if os.Geteuid() != 0 || !validKey(key) {
		return errors.New("System Keychain enrollment requires administrator approval and a valid OpenAI key")
	}
	return verifyEnrollment(key, C.broker_vault_enroll_system((*C.uchar)(&key[0]), C.UInt32(len(key))), ReadSystem)
}

func verifyEnrollment(key []byte, status C.int, readKey func() ([]byte, error)) error {
	if status != C.BROKER_VAULT_DUPLICATE {
		if err := vaultStatus(status); err != nil {
			return err
		}
	}
	stored, err := readKey()
	if err != nil {
		if status == C.BROKER_VAULT_DUPLICATE && errors.Is(err, ErrInvalidStoredKey) {
			return ErrDifferentKey
		}
		return err
	}
	defer clear(stored)
	if subtle.ConstantTimeCompare(stored, key) != 1 {
		return ErrDifferentKey
	}
	return nil
}

func terminalKey(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, errors.New("credential enrollment requires a private terminal")
	}
	defer tty.Close()
	return readTerminalKey(ctx, tty)
}

func readTerminalKey(ctx context.Context, tty *os.File) (key []byte, result error) {
	fd := int(tty.Fd())
	previous, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		return nil, errors.New("credential enrollment requires a private terminal")
	}
	hidden := *previous
	hidden.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	// A noncanonical read wakes after 100 ms even when no input arrives.
	hidden.Cc[unix.VMIN], hidden.Cc[unix.VTIME] = 0, 1
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETAF, &hidden); err != nil {
		return nil, errors.New("could not disable terminal echo")
	}
	defer func() {
		// Flush unread input before echo returns, without waiting for terminal output.
		flushed := C.tcflush(C.int(fd), C.TCIFLUSH)
		if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, previous); err != nil || flushed != 0 {
			clear(key)
			key = nil
			result = errors.New("could not restore terminal settings")
		}
		_, _ = unix.Write(fd, []byte("\n"))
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
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := unix.Read(fd, input[:])
		if errors.Is(err, unix.EINTR) || err == nil && n == 0 {
			continue
		}
		if err != nil || n != 1 {
			return nil, errors.New("credential terminal unavailable")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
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

// RemoveSystem deletes only the broker's item from System Keychain. Callers
// run it after administrator approval; it reports ErrNoStoredKey when the
// item is already absent.
func RemoveSystem() error {
	if os.Geteuid() != 0 {
		return errors.New("System Keychain removal requires administrator approval")
	}
	switch status := C.broker_vault_remove_system(); status {
	case C.BROKER_VAULT_OK:
		return nil
	case C.BROKER_VAULT_MISSING:
		return ErrNoStoredKey
	default:
		return errors.New("System Keychain removal is unconfirmed")
	}
}

// ReplaceSystem removes any saved item and enrolls key in its place. If the
// enrollment then fails, the vault holds no key and the caller reports that.
func ReplaceSystem(key []byte) error {
	if os.Geteuid() != 0 || !validKey(key) {
		return errors.New("System Keychain replacement requires administrator approval and a valid OpenAI key")
	}
	if err := RemoveSystem(); err != nil && !errors.Is(err, ErrNoStoredKey) {
		return err
	}
	return EnrollSystem(key)
}
