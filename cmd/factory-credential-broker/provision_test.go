package main

import (
	"bytes"
	"testing"
)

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
