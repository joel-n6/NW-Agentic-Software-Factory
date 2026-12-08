package main

import (
	"net/http"
)

const credentialStatusPath = "/v1/control/credential-status"

var noSpendingPolicy = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusServiceUnavailable)
})

// Status reports only whether the custodian can read its current Keychain item.
// The control listener authenticates the enrolled UID before HTTP dispatch.
func withCredentialStatus(next http.Handler, readKey func() ([]byte, error)) http.Handler {
	// A stalled Keychain read must not consume every control connection and
	// prevent the controller from revoking an in-flight launch.
	probe := make(chan struct{}, 1)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != credentialStatusPath {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet || r.ContentLength != 0 || len(r.TransferEncoding) != 0 ||
			len(r.Header.Values("Authorization")) != 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if uid, ok := brokerPeerUID(r.Context()); !ok || uid == 0 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		select {
		case probe <- struct{}{}:
			defer func() { <-probe }()
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		key, err := readKey()
		if err != nil || len(key) == 0 {
			clear(key)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		clear(key)
		w.WriteHeader(http.StatusNoContent)
	})
}

func brokerControlHandler(revoke, closeUnstarted controllerClosure, readKey func() ([]byte, error)) http.Handler {
	return withCredentialStatus(revocations(revoke, closeUnstarted), readKey)
}
