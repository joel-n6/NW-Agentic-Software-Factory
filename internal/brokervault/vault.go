package brokervault

import "bytes"

func validKey(key []byte) bool {
	if len(key) < 16 || len(key) > 500 || !bytes.HasPrefix(key, []byte("sk-")) {
		return false
	}
	for _, ch := range key[3:] {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
			return false
		}
	}
	return true
}
