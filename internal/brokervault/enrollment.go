package brokervault

import "errors"

// ErrDifferentKey means a readable item exists but does not match the key
// supplied for exact-match enrollment. No key material is included.
var ErrDifferentKey = errors.New("a different broker key is already enrolled; retire it before replacing it")

// ErrAccessPolicy means an existing item cannot be used by this broker build.
var ErrAccessPolicy = errors.New("provider Keychain access policy differs from the broker identity; retire the old item and enroll again")

// ErrInvalidStoredKey means a readable item is not a usable provider key.
var ErrInvalidStoredKey = errors.New("Keychain item is not an OpenAI-issued key")

// ErrNoStoredKey means the vault holds no broker item to remove.
var ErrNoStoredKey = errors.New("no broker key is saved")
