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

func TestAttemptSpendingReadsOneAuthenticatedPage(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "factory-readback-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "control.sock")

	first := contracts.SHA256([]byte("first"))
	second := contracts.SHA256([]byte("second"))
	a := contracts.AttemptSpend{LaunchSHA256: first, ObservedAt: "2026-12-01T00:00:00Z", Ceiling: 50, Reserved: 50, Remaining: 10}
	b := a
	b.LaunchSHA256 = second
	b.Reserved = 0
	unknown := a
	unknown.LaunchSHA256 = contracts.SHA256([]byte("foreign"))
	bad := a
	bad.Reserved = 49
	for _, tc := range []struct {
		name  string
		reply []contracts.AttemptSpend
		want  bool
	}{
		{"reordered", []contracts.AttemptSpend{b, a}, true}, {"unknown", []contracts.AttemptSpend{a, unknown}, false}, {"duplicate", []contracts.AttemptSpend{a, a}, false}, {"contradiction", []contracts.AttemptSpend{bad, b}, false}, {"missing", nil, false}, {"legacy", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var pins []string
				if r.Method != "POST" || r.RequestURI != "/v1/control/attempt-spend" || json.NewDecoder(r.Body).Decode(&pins) != nil || len(pins) != 2 || pins[0] != first || pins[1] != second {
					t.Error("wrong operation")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.name == "legacy" {
					http.NotFound(w, r)
					return
				}
				if tc.reply == nil {
					_ = json.NewEncoder(w).Encode([]map[string]any{{"launch_sha256": first, "observed_at": a.ObservedAt, "one_call_ceiling_micro_usd": 50}})
					return
				}
				_ = json.NewEncoder(w).Encode(tc.reply)
			})}
			done := make(chan struct{})
			go func() { defer close(done); _ = srv.Serve(listener) }()
			defer func() { _ = srv.Close(); <-done }()
			items := []contracts.OperatorWork{{BuilderLaunchSHA256: first, State: "failed"}, {BuilderLaunchSHA256: second}, {Spend: &a}}
			observeAttemptSpend(t.Context(), path, uint32(os.Geteuid()), items)
			if items[0].State != "failed" || items[2].Spend != nil {
				t.Fatal("unrelated data changed or stale evidence")
			}
			if tc.want {
				if items[0].Spend == nil || *items[0].Spend != a || items[1].Spend == nil || *items[1].Spend != b {
					t.Fatal("wrong attempt")
				}
			} else if items[0].Spend != nil || items[1].Spend != nil {
				t.Fatal("partial page trusted")
			}
		})
	}
}
