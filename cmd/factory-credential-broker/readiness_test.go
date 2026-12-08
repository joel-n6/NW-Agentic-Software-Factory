package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSystemReadinessBeforeFunding(t *testing.T) {
	reads := 0
	control := withCredentialStatus(noSpendingPolicy, func() ([]byte, error) {
		reads++
		return []byte("synthetic fixture"), nil
	})
	for _, target := range []struct {
		handler http.Handler
		method  string
		path    string
		want    int
	}{
		{noSpendingPolicy, http.MethodPost, "/v1/responses", http.StatusServiceUnavailable},
		{control, http.MethodPost, "/v1/control/revoke", http.StatusServiceUnavailable},
		{control, http.MethodGet, credentialStatusPath, http.StatusNoContent},
	} {
		request := httptest.NewRequest(target.method, target.path, nil)
		request = request.WithContext(context.WithValue(request.Context(), brokerPeerKey{}, uint32(502)))
		response := httptest.NewRecorder()
		target.handler.ServeHTTP(response, request)
		if response.Code != target.want || response.Body.Len() != 0 {
			t.Fatalf("%s: expected an empty %d response, got %d", target.path, target.want, response.Code)
		}
	}
	if reads != 1 {
		t.Fatalf("only readiness may read the credential, got %d reads", reads)
	}
}

func TestCredentialStatusReadsOnlyForAuthenticatedController(t *testing.T) {
	const fixture = "sk-synthetic-credential-that-must-not-be-exported"
	for _, row := range []struct {
		name, method, path string
		uid                uint32
		unavailable        bool
		want, reads        int
	}{
		{"readable", "GET", credentialStatusPath, 502, false, 204, 1},
		{"locked", "GET", credentialStatusPath, 502, true, 503, 1},
		{"unidentified", "GET", credentialStatusPath, 0, false, 403, 0},
		{"other method", "POST", credentialStatusPath, 502, false, 400, 0},
		{"unrecognized path", "GET", credentialStatusPath + "/other", 502, false, 404, 0},
	} {
		t.Run(row.name, func(t *testing.T) {
			var reads int
			key := []byte(fixture)
			handler := withCredentialStatus(http.NotFoundHandler(), func() ([]byte, error) {
				reads++
				if row.unavailable {
					return key, errors.New(fixture)
				}
				return key, nil
			})
			request := httptest.NewRequest(row.method, row.path, nil)
			request = request.WithContext(context.WithValue(request.Context(), brokerPeerKey{}, row.uid))
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != row.want || reads != row.reads ||
				row.path == credentialStatusPath && response.Body.Len() != 0 ||
				bytes.Contains(response.Body.Bytes(), []byte(fixture)) {
				t.Fatalf("unexpected credential status: %d, reads %d, body bytes %d", response.Code, reads, response.Body.Len())
			}
			if reads > 0 && !bytes.Equal(key, make([]byte, len(key))) {
				t.Fatal("credential bytes were not cleared")
			}
		})
	}
}
