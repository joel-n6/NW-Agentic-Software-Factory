package brokervault

import "errors"

// ErrDifferentKey means a readable item exists but does not match the key
// supplied for exact-match enrollment. No key material is included.
var ErrDifferentKey = errors.New("a different broker key is already enrolled; retire it before replacing it")
