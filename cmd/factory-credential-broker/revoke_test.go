package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokertransport"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const revokeFixture = `{"scope":{"source_id":"fixture","project_id":"project","repository_id":"repo"},"run":{"workflow_id":"wf","run_id":"run"},"step_id":"build","attempt_id":"one","launch_id":"launch"}`

func TestRevocationReferenceRequiresAnExactPinnedObject(t *testing.T) {
	ref, err := readRevocation(strings.NewReader(revokeFixture), contracts.SHA256([]byte(revokeFixture)))
	if err != nil || ref.LaunchID != "launch" {
		t.Fatalf("pinned reference refused: %v", err)
	}
	for _, input := range []string{
		`{}`, `null`, revokeFixture + revokeFixture,
		strings.Replace(revokeFixture, `"step_id":`, `"peer_uid":4,"step_id":`, 1),
		strings.Replace(revokeFixture, `"step_id":`, `"step_id":"dupe","step_id":`, 1),
		strings.Repeat(" ", maxRevocationBytes+1),
	} {
		if _, err := readRevocation(strings.NewReader(input), contracts.SHA256([]byte(input))); err == nil {
			t.Fatal("revocation accepted a malformed reference")
		}
	}
	if _, err := readRevocation(strings.NewReader(revokeFixture+"\n"), contracts.SHA256([]byte(revokeFixture))); err == nil {
		t.Fatal("revocation accepted changed bytes against the original pin")
	}
}

func TestControlAcknowledgesOnlyAnAuthenticatedDurableRevocation(t *testing.T) {
	const peer = 123
	for _, test := range []struct {
		name   string
		uid    uint32
		body   string
		policy error
		code   int
		called bool
	}{
		{"missing", 0, revokeFixture, nil, http.StatusForbidden, false},
		{"bad-ref", peer, "{}", nil, http.StatusBadRequest, false},
		{"foreign", peer, revokeFixture, brokerpolicy.ErrDenied, http.StatusForbidden, true},
		{"uncertain", peer, revokeFixture, errors.New("private fixture error"), http.StatusServiceUnavailable, true},
		{"durable", peer, revokeFixture, nil, http.StatusNoContent, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			attempted := false
			operation := func(_ context.Context, uid uint32, ref contracts.LaunchRef) error {
				attempted = true
				if uid != peer || ref.LaunchID != "launch" {
					t.Fatal("control did not pass the kernel-authenticated peer and exact reference")
				}
				return test.policy
			}
			handler := revocations(operation, operation)
			req := httptest.NewRequest(http.MethodPost, revokePath, strings.NewReader(test.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Peer-UID", "0")
			if test.uid != 0 {
				req = req.WithContext(brokerConnContext(req.Context(), &quotaConn{uid: test.uid}))
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != test.code || attempted != test.called ||
				strings.Contains(w.Body.String(), "private fixture error") ||
				(w.Code == http.StatusNoContent && w.Body.Len() != 0) {
				t.Fatalf("status %d, attempted %t", w.Code, attempted)
			}
		})
	}
}

func TestControlClosureRoutesDoNotSubstituteForEachOther(t *testing.T) {
	for _, test := range []struct {
		path        string
		closeResult error
		status      int
		revokeCalls int
		closeCalls  int
	}{
		{revokePath, nil, http.StatusForbidden, 1, 0},
		{closeUnstartedPath, nil, http.StatusNoContent, 0, 1},
		{closeUnstartedPath, errors.New("protected state unavailable"), http.StatusServiceUnavailable, 0, 1},
		{closeUnstartedPath + "?anything", nil, http.StatusNotFound, 0, 0},
	} {
		var revoked, closed int
		handler := revocations(func(context.Context, uint32, contracts.LaunchRef) error {
			revoked++
			return brokerpolicy.ErrDenied
		}, func(context.Context, uint32, contracts.LaunchRef) error {
			closed++
			return test.closeResult
		})
		ctx := brokerConnContext(t.Context(), &quotaConn{uid: 123})
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, test.path, strings.NewReader(revokeFixture))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != test.status || revoked != test.revokeCalls || closed != test.closeCalls {
			t.Fatalf("%s: response=%d revoke=%d close=%d", test.path, w.Code, revoked, closed)
		}
	}
}

func TestControllerRevocationIsUnavailableOnDataSocket(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the control client must be an unprivileged account")
	}
	dir := unixRuntime(t)
	durable := make(chan bool, 1)
	gateway := brokertransport.New(func(context.Context, uint32, string, []byte) (brokerpolicy.Permit, error) {
		t.Error("control request reached provider authorization")
		return brokerpolicy.Permit{}, brokerpolicy.ErrDenied
	}, brokerPeerUID, func() ([]byte, error) {
		t.Error("control request opened the key")
		return nil, errors.New("unexpected key access")
	}, nil)
	operation := func(_ context.Context, uid uint32, ref contracts.LaunchRef) error {
		durable <- uid == uint32(os.Geteuid()) && ref.LaunchID == "launch"
		return nil
	}
	control := revocations(operation, operation)
	cancel, done := startBrokerEndpoints(t, dir, gateway, control, withCredentialStatus(http.NotFoundHandler(), func() ([]byte, error) {
		return []byte("sk-synthetic-readiness"), nil
	}))
	for _, test := range []struct {
		socket, path string
		want         int
	}{
		{socketName, revokePath, http.StatusNotFound},
		{socketName, closeUnstartedPath, http.StatusNotFound},
		{controlName, "/v1/responses", http.StatusNotFound},
		{controlName, revokePath, http.StatusNoContent},
	} {
		path := filepath.Join(dir, test.socket)
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0666 {
			t.Fatalf("unprotected Unix socket %s: %v", test.socket, err)
		}
		client := unixClient(path)
		response, err := client.Post("http://broker.invalid"+test.path, "application/json", strings.NewReader(revokeFixture))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
		client.CloseIdleConnections()
		if response.StatusCode != test.want {
			t.Fatalf("%s: %s returned %d", test.socket, test.path, response.StatusCode)
		}
	}
	for socket, want := range map[string]int{socketName: http.StatusNotFound, controlName: http.StatusNotFound, readinessName: http.StatusNoContent} {
		client := unixClient(filepath.Join(dir, socket))
		response, err := client.Get("http://broker.invalid" + credentialStatusPath)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		client.CloseIdleConnections()
		if response.StatusCode != want {
			t.Fatalf("%s readiness status = %d, want %d", socket, response.StatusCode, want)
		}
	}
	select {
	case ok := <-durable:
		if !ok {
			t.Fatal("control callback did not receive actual Unix peer and launch")
		}
	default:
		t.Fatal("control callback was never invoked")
	}
	cancel()
	waitStopped(t, done)
	for _, name := range []string{socketName, controlName, readinessName} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("endpoint %s was not retired: %v", name, err)
		}
	}
}

func TestControlOccupantFencesRecoveryOfBothSockets(t *testing.T) {
	dir := unixRuntime(t)
	gateway := filepath.Join(dir, socketName)
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: gateway, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.Lstat(gateway)
	if err != nil {
		t.Fatal(err)
	}
	control := filepath.Join(dir, controlName)
	sentinel := []byte("occupied control path")
	if err := os.WriteFile(control, sentinel, 0600); err != nil {
		t.Fatal(err)
	}
	if err := serve(t.Context(), dir, uint32(os.Geteuid()), http.NotFoundHandler(), http.NotFoundHandler(), http.NotFoundHandler()); err == nil {
		t.Fatal("accepted an occupied control path")
	}
	got, err := os.ReadFile(control)
	after, absent := os.Lstat(gateway)
	if err != nil || !bytes.Equal(got, sentinel) || absent != nil || !os.SameFile(before, after) {
		t.Fatal("a failed startup changed either existing path")
	}
}
