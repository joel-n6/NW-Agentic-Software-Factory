//go:build darwin && cgo

package main

/*
#cgo nwaf_service_developer_id CFLAGS: -DNWAF_SERVICE_DEVELOPER_ID
#cgo nwaf_reader_trial CFLAGS: -DNWAF_READER_TRIAL
#cgo CFLAGS: -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#define FACTORY_ACCEPTANCE_SERVICE
#include "../../internal/brokervault/vault_darwin.h"
*/
import "C"

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"os"
)

// This binary never accepts caller-supplied key material or exports a key.
// Enrollment cannot replace an existing key. All runtime reads disallow UI.
func useKey(enroll bool, use func(ed25519.PrivateKey) error) error {
	var seed [ed25519.SeedSize]byte
	defer clear(seed[:])
	if enroll {
		if os.Geteuid() != 0 {
			return errHold
		}
		rand.Read(seed[:])
		if C.broker_vault_enroll_system((*C.uchar)(&seed[0]), C.UInt32(len(seed))) != C.BROKER_VAULT_OK {
			return errHold
		}
	}
	var buf [C.BROKER_KEY_MAX_BYTES]byte
	defer clear(buf[:])
	var n C.UInt32
	if C.broker_vault_read_system((*C.uchar)(&buf[0]), &n) != C.BROKER_VAULT_OK || n != ed25519.SeedSize || (enroll && subtle.ConstantTimeCompare(seed[:], buf[:n]) != 1) {
		return errHold
	}
	key := ed25519.NewKeyFromSeed(buf[:n])
	defer clear(key)
	return use(key)
}
