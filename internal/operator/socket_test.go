//go:build darwin || linux

package operator

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func socketDir(t *testing.T) string {
	t.Helper()
	p, err := os.MkdirTemp("/tmp", "factory-local-op-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(p) })
	return p
}

func TestKernelPeerAndPrivateSocketLifecycle(t *testing.T) {
	dir := socketDir(t)
	path := filepath.Join(dir, "operator.sock")
	original, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	original.SetUnlinkOnClose(false)
	// A crash just after bind can leave the kernel-created file permissions.
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	var calls int
	fn := func(_ context.Context, uid uint32, request Request) (contracts.Admission, error) {
		calls++
		if uid != uint32(os.Geteuid()) {
			return contracts.Admission{}, errors.New("unknown kernel identity")
		}
		digest, _ := contracts.Digest(request.Manifest)
		return contracts.Admission{SchemaVersion: contracts.Version, Scope: request.Manifest.Scope, RequestDigest: digest,
			Run: contracts.RunRef{WorkflowID: request.Manifest.WorkflowID(), RunID: request.RunID}}, nil
	}
	if server, err := Bind(t.Context(), path, fn); err == nil {
		_ = server.Close()
		t.Fatal("took over a live owner socket")
	}
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}
	var start sync.WaitGroup
	results := make(chan *Server, 2)
	for range 2 {
		start.Go(func() { server, _ := Bind(t.Context(), path, fn); results <- server })
	}
	start.Wait()
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		for _, s := range []*Server{first, second} {
			if s != nil {
				_ = s.Close()
			}
		}
		t.Fatal("concurrent launch must have one winning socket")
	}
	if first == nil {
		first = second
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || !private(info, uint32(os.Geteuid()), 0o600) {
		_ = first.Close()
		t.Fatalf("operator did not bind private socket: %v", err)
	}
	finished := make(chan error, 1)
	go func() { finished <- first.Serve() }()
	m := contracts.Manifest{Scope: contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "native"}}
	if _, err := Call(t.Context(), path, Request{SchemaVersion: contracts.Version, Operation: Status, RunID: "existing-run", Manifest: m}); err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket survived listener cleanup: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected one owner operation, got %d", calls)
	}
	if err := os.WriteFile(path, []byte("do not replace"), 0o600); err != nil {
		t.Fatal(err)
	}
	if server, err := Bind(t.Context(), path, fn); err == nil {
		_ = server.Close()
		t.Fatal("replaced a regular file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "do not replace" {
		t.Fatal("unrelated path was changed")
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if server, err := Bind(t.Context(), filepath.Join(dir, "public.sock"), fn); err == nil {
		_ = server.Close()
		t.Fatal("bound a non-private parent")
	}
}

func TestOperatorRejectsForeignPeerAndUntrustedFields(t *testing.T) {
	h := handle(100, func(context.Context, uint32, Request) (contracts.Admission, error) {
		t.Error("unauthorized or invalid request was dispatched")
		return contracts.Admission{}, nil
	}, ViewHandlers{
		List: func(context.Context, string) (contracts.OperatorWorkPage, error) {
			t.Error("unauthorized or invalid work request was dispatched")
			return contracts.OperatorWorkPage{}, nil
		},
		Export: func(context.Context, Request) (contracts.EvidenceExport, error) {
			t.Error("unauthorized or invalid export request was dispatched")
			return contracts.EvidenceExport{}, nil
		},
	})
	for _, tc := range []struct {
		identity peer
		path     string
		body     []byte
		want     int
	}{
		{peer{uid: 101, valid: true}, endpoint, []byte(`{}`), http.StatusForbidden},
		{peer{uid: 100, valid: false}, endpoint, []byte(`{}`), http.StatusForbidden},
		{peer{uid: 100, valid: true}, endpoint, []byte(`{"schema_version":1,"operation":"cancel","run_id":"run","manifest":{},"actor":100}`), http.StatusBadRequest},
		{peer{uid: 100, valid: true}, endpoint, []byte(`{"schema_version":1,"operation":"cancel","run_id":"run","manifest":{},"receipt_path":"local"}`), http.StatusBadRequest},
		{peer{uid: 100, valid: true}, endpoint, []byte(`{"schema_version":1,"operation":"cancel","run_id":"run","run_id":"different","manifest":{}}`), http.StatusBadRequest},
		{peer{uid: 101, valid: true}, endpoint, []byte(`{"schema_version":1,"operation":"export","run_id":"run","manifest":{}}`), http.StatusForbidden},
		{peer{uid: 100, valid: true}, endpoint, []byte(`{"schema_version":1,"operation":"export","run_id":"run","manifest":{},"artifact_path":"/private"}`), http.StatusBadRequest},
		{peer{uid: 101, valid: true}, listEndpoint, []byte(`{"schema_version":1}`), http.StatusForbidden},
		{peer{uid: 100, valid: true}, listEndpoint, []byte(`{"schema_version":1,"scope":{"repository_id":"foreign"}}`), http.StatusBadRequest},
		{peer{uid: 100, valid: true}, listEndpoint, []byte(`{"schema_version":1,"after":"../foreign"}`), http.StatusBadRequest},
		{peer{uid: 100, valid: true}, endpoint, bytes.Repeat([]byte("x"), maxWire+1), http.StatusBadRequest},
	} {
		ctx := context.WithValue(t.Context(), peerKey{}, tc.identity)
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, tc.path, bytes.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("got %d, want %d", rec.Code, tc.want)
		}
	}
}

func TestShutdownWaitsForOwnerOperation(t *testing.T) {
	path := filepath.Join(socketDir(t), "operator.sock")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	finish, release := context.WithCancel(ctx)
	defer release()
	started := make(chan struct{})
	s, err := Bind(ctx, path, func(_ context.Context, _ uint32, request Request) (contracts.Admission, error) {
		close(started)
		<-finish.Done()
		digest, _ := contracts.Digest(request.Manifest)
		return contracts.Admission{SchemaVersion: contracts.Version, Scope: request.Manifest.Scope, RequestDigest: digest,
			Run: contracts.RunRef{WorkflowID: request.Manifest.WorkflowID(), RunID: request.RunID}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	serving := make(chan error, 1)
	go func() { serving <- s.Serve() }()
	called := make(chan error, 1)
	go func() {
		manifest := contracts.Manifest{Scope: contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "native"}}
		_, err := Call(ctx, path, Request{SchemaVersion: contracts.Version, Operation: Status, RunID: "existing-run", Manifest: manifest})
		called <- err
	}()
	select {
	case <-started:
	case err := <-called:
		t.Fatalf("owner callback did not run: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	drained := make(chan error, 1)
	go func() { drained <- s.Shutdown(ctx) }()
	if err := <-serving; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-drained:
		t.Fatalf("shutdown returned with an active owner callback: %v", err)
	default:
	}
	release()
	if err := <-called; err != nil {
		t.Fatal(err)
	}
	if err := <-drained; err != nil {
		t.Fatal(err)
	}
}
