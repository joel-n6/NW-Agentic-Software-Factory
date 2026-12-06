package main

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

const (
	revokePath         = "/v1/control/revoke"
	closeUnstartedPath = "/v1/control/close-undispatched"
	maxRevocationBytes = 4096
)

// readRevocation binds the administrator's decision to exact input bytes.
func readRevocation(r io.Reader, pin string) (contracts.LaunchRef, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxRevocationBytes+1))
	if err != nil || len(raw) > maxRevocationBytes || contracts.SHA256(raw) != pin {
		return contracts.LaunchRef{}, errors.New("launch reference differs from its approved digest or exceeds the size limit")
	}
	return decodeRevocation(raw)
}

func decodeRevocation(raw []byte) (contracts.LaunchRef, error) {
	var ref contracts.LaunchRef
	if jsoninput.DecodeBounded(raw, &ref, maxRevocationBytes) != nil || ref.Validate() != nil {
		return contracts.LaunchRef{}, errors.New("expected one exact launch reference")
	}
	return ref, nil
}

type controllerClosure func(context.Context, uint32, contracts.LaunchRef) error

// revocations is installed only on the control socket. Both operations
// authenticate the local controller using the UID from the Unix listener.
func revocations(revoke, closeUnstarted controllerClosure) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var closeLaunch controllerClosure
		switch r.RequestURI {
		case revokePath:
			closeLaunch = revoke
		case closeUnstartedPath:
			closeLaunch = closeUnstarted
		default:
			http.NotFound(w, r)
			return
		}
		uid, ok := brokerPeerUID(r.Context())
		if !ok || uid == 0 {
			http.Error(w, "revocation refused", http.StatusForbidden)
			return
		}
		mediaType, _, invalidMedia := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if len(r.Header.Values("Content-Type")) != 1 || invalidMedia != nil || mediaType != "application/json" ||
			len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Content-Encoding")) != 0 ||
			len(r.TransferEncoding) != 0 || r.ContentLength < 1 || r.ContentLength > maxRevocationBytes {
			http.Error(w, "invalid revocation request", http.StatusBadRequest)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxRevocationBytes+1))
		ref, invalid := decodeRevocation(raw)
		if err != nil || int64(len(raw)) != r.ContentLength || invalid != nil {
			http.Error(w, "invalid revocation request", http.StatusBadRequest)
			return
		}
		err = closeLaunch(r.Context(), uid, ref)
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, brokerpolicy.ErrDenied):
			http.Error(w, "revocation refused", http.StatusForbidden)
		default:
			http.Error(w, "cannot confirm durable revocation", http.StatusServiceUnavailable)
		}
	})
}
