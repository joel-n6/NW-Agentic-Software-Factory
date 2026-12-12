package main

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokervault"
)

func TestEnrollmentResultDistinguishesDifferentStoredKey(t *testing.T) {
	if enrollmentResultCode(nil) != 0 ||
		enrollmentResultCode(brokervault.ErrDifferentKey) != 2 ||
		enrollmentResultCode(brokervault.ErrAccessPolicy) != 3 ||
		enrollmentResultCode(brokervault.ErrNoStoredKey) != 4 ||
		enrollmentResultCode(errors.New("Keychain readback unavailable")) != 1 {
		t.Fatal("enrollment result failed to distinguish confirmed, conflict, and unknown")
	}
}

func TestElevatedEnrollmentChildHasItsOwnDeadline(t *testing.T) {
	start := time.Now()
	err := runBoundedEnrollmentCommand("/bin/sh", []string{"-c", "while :; do :; done"}, []byte("synthetic fixture"), 30*time.Millisecond)
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("stalled enrollment child was not bounded: %v", err)
	}
}

func TestElevatedEnrollmentResultIsOneBoundedStatusByte(t *testing.T) {
	for _, row := range []struct {
		name, command string
		wantConflict  bool
		wantPolicy    bool
		wantSuccess   bool
		wantMissing   bool
	}{
		{"confirmed", "printf '\\000'", false, false, true, false},
		{"different-key", "printf '\\002'", true, false, false, false},
		{"incompatible-acl", "printf '\\003'", false, true, false, false},
		{"no-saved-key", "printf '\\004'", false, false, false, true},
		{"malformed", "printf '\\000\\000'", false, false, false, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			err := runBoundedEnrollmentCommand("/bin/sh", []string{"-c", row.command}, []byte("synthetic fixture"), time.Second)
			if (err == nil) != row.wantSuccess || errors.Is(err, brokervault.ErrDifferentKey) != row.wantConflict ||
				errors.Is(err, brokervault.ErrAccessPolicy) != row.wantPolicy ||
				errors.Is(err, brokervault.ErrNoStoredKey) != row.wantMissing {
				t.Fatalf("unexpected bounded enrollment result: %v", err)
			}
		})
	}
}

func TestEnrollmentRequiresExactlyOneBoundedFrame(t *testing.T) {
	for _, test := range []struct {
		name  string
		frame []byte
		valid bool
	}{
		{"exact", []byte{0, 3, 'a', 'b', 'c'}, true},
		{"short length", []byte{0}, false},
		{"empty", []byte{0, 0}, false},
		{"too large", []byte{1, 245}, false},
		{"short key", []byte{0, 3, 'a', 'b'}, false},
		{"trailing payload", []byte{0, 3, 'a', 'b', 'c', 'd'}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var key [maxEnrollmentKeyBytes]byte
			length, err := readEnrollmentFrame(bytes.NewReader(test.frame), key[:])
			if test.valid {
				if err != nil || length != 3 || !bytes.Equal(key[:length], []byte("abc")) {
					t.Fatalf("valid key frame was refused: %v", err)
				}
			} else if err != errEnrollmentFrame || length != 0 {
				t.Fatal("malformed key frame was accepted")
			}
		})
	}
}
