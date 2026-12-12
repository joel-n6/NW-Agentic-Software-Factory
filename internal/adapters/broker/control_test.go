package broker

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRevocationAuthenticatesUnixPeerAndExactRequest(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "factory-broker-control-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "control.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ref := contracts.LaunchRef{
		Scope:  contracts.Scope{ProjectID: "test", RepositoryID: "repo", SourceID: "fixture"},
		Run:    contracts.RunRef{WorkflowID: "work", RunID: "run"},
		StepID: "builder", AttemptID: "one", LaunchID: "fixture",
	}
	var requests atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got contracts.LaunchRef
		if r.Method != http.MethodPost ||
			r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&got) != nil || got != ref {
			t.Error("control request carried unexpected metadata or scope")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch number := requests.Add(1); {
		case number == 1 && r.URL.Path == brokerRevokePath:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case number == 2 && r.URL.Path == brokerRevokePath:
		case number == 3 && r.URL.Path == brokerClosePath:
		default:
			t.Error("control request used the wrong operation")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(listener)
	}()
	t.Cleanup(func() { _ = srv.Close(); <-done })

	own := uint32(os.Geteuid())
	if err := sendControlRequest(t.Context(), path, own+1, brokerRevokePath, ref); !errors.Is(err, brokerRevocationUnconfirmed) {
		t.Fatal("mismatched peer could confirm revocation")
	}
	if requests.Load() != 0 {
		t.Fatal("launch identity reached the untrusted endpoint")
	}
	if err := sendControlRequest(t.Context(), path, own, brokerRevokePath, ref); !errors.Is(err, brokerRevocationUnconfirmed) {
		t.Fatal("unavailable broker was accepted as confirmed")
	}
	if err := sendControlRequest(t.Context(), path, own, brokerRevokePath, ref); err != nil || requests.Load() != 2 {
		t.Fatalf("exact revocation acknowledgment failed: %v", err)
	}
	if err := sendControlRequest(t.Context(), path, own, brokerClosePath, ref); err != nil || requests.Load() != 3 {
		t.Fatalf("no-dispatch control acknowledgment failed: %v", err)
	}
}

func TestCredentialStatusUsesAuthenticatedUnixControlSocket(t *testing.T) {
	var reads atomic.Int32
	dir, err := os.MkdirTemp("/tmp", "factory-broker-readiness-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "control.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.RequestURI != credentialStatusPath ||
			r.ContentLength != 0 || r.Header.Get("Authorization") != "" {
			t.Error("readiness request carried unexpected credentials, payload, or path")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch reads.Add(1) {
		case 1, 7:
			w.WriteHeader(http.StatusNoContent)
		case 2:
			w.WriteHeader(http.StatusConflict)
		case 3, 6:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusTooManyRequests)
		}
	})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() { _ = server.Close(); <-done })
	if status := credentialStatus(t.Context(), path, uint32(os.Geteuid())); status != "keychain-readable" {
		t.Fatalf("authenticated status = %q", status)
	}
	if status := credentialStatus(t.Context(), path, uint32(os.Geteuid())); status != "probe-busy" {
		t.Fatalf("overlapping status = %q", status)
	}
	if status := credentialStatus(t.Context(), path, uint32(os.Geteuid())); status != "keychain-unavailable" {
		t.Fatalf("unavailable status = %q", status)
	}
	if status := credentialStatus(t.Context(), path, uint32(os.Geteuid())); status != "probe-busy" {
		t.Fatalf("rate-limited status = %q", status)
	}
	for _, response := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		if status := legacyStatus(t.Context(), path, uint32(os.Geteuid())); status != "broker-unreachable" {
			t.Fatalf("ambiguous HTTP %d treated as legacy: %s", response, status)
		}
	}
	if status := legacyStatus(t.Context(), path, uint32(os.Geteuid())); status != "broker-upgrade-required" {
		t.Fatalf("legacy response = %q", status)
	}
	if status := legacyStatus(t.Context(), path+".missing", uint32(os.Geteuid())); status != "broker-unreachable" {
		t.Fatalf("stopped broker = %q", status)
	}
	if status := credentialStatus(t.Context(), path, uint32(os.Geteuid())+1); status != "broker-unreachable" {
		t.Fatalf("foreign broker status = %q", status)
	}
}
