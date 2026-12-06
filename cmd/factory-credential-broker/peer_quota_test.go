package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokertransport"
	"golang.org/x/time/rate"
)

func TestBrokerQuotaPreservesSlotsAndRequestsForOtherPeer(t *testing.T) {
	q := newPeerQuotas()
	now := time.Now()
	const first, second uint32 = 501, 502
	for range maxPeerConnections {
		if !q.admit(first, now) {
			t.Fatal("first peer could not use its available connection slots")
		}
	}
	for range 100 {
		if q.admit(first, now) {
			t.Fatal("first peer exceeded its connection limit")
		}
	}
	if !q.admit(second, now) {
		t.Fatal("first peer denied a second peer's connection")
	}
	for range 4 {
		if !q.allow(first, now) {
			t.Fatal("first peer could not use its own burst")
		}
	}
	for range 100 {
		if q.allow(first, now) {
			t.Fatal("first peer exceeded its request burst")
		}
	}
	for range 4 {
		if !q.allow(second, now) {
			t.Fatal("first peer denied another peer's request burst")
		}
	}

	// Other independent peers still share the absolute connection and
	// request limits.
	for uid := second + 1; q.connections < maxBrokerConnections; uid++ {
		if !q.admit(uid, now) {
			t.Fatal("aggregate connection capacity disappeared early")
		}
	}
	if q.admit(999, now) {
		t.Fatal("aggregate connection limit bypassed")
	}
	for uid := second + 1; uid < second+3; uid++ {
		for range 4 {
			if !q.allow(uid, now) {
				t.Fatal("aggregate request capacity disappeared early")
			}
		}
	}
	if q.allow(second+3, now) {
		t.Fatal("aggregate request burst bypassed")
	}

	q.release(first)
	if !q.admit(999, now) {
		t.Fatal("closing a connection did not restore a shared slot")
	}
	if q.allow(first, now) {
		t.Fatal("closing a connection reset the peer request limit")
	}
}

func TestBrokerQuotaBoundsPeerTableAndNeverEvictsAnActivePeer(t *testing.T) {
	q := newPeerQuotas()
	now := time.Now()
	if !q.admit(0, now) {
		t.Fatal("initial peer not admitted")
	}
	for uid := uint32(1); uid < maxTrackedPeers; uid++ {
		if !q.admit(uid, now) {
			t.Fatal("could not fill test peer table")
		}
		q.release(uid)
	}
	if q.admit(maxTrackedPeers, now) || len(q.peers) != maxTrackedPeers {
		t.Fatal("room was made by resetting quota of a recently active peer")
	}
	if !q.admit(maxTrackedPeers, time.Now().Add(peerIdle+time.Second)) {
		t.Fatal("expired idle entries prevented a new peer")
	}
	if len(q.peers) != 2 || q.peers[0].connections != 1 {
		t.Fatal("peer-table eviction removed an active connection")
	}
}

func TestBrokerRequiresKernelUIDAndIgnoresClaimedUID(t *testing.T) {
	quotas := newPeerQuotas()
	quotas.global = rate.NewLimiter(0, 8)
	var calls atomic.Int32
	h := quotas.limitRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		uid, ok := r.Context().Value(brokerPeerKey{}).(uint32)
		if !ok || uid != uint32(os.Geteuid()) {
			t.Error("handler did not receive the kernel UID")
		}
		quotas.mu.Lock()
		quotas.peers[uid].requests = rate.NewLimiter(0, 0)
		quotas.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	claimed := strconv.Itoa(os.Geteuid() + 1)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	req.Header.Set("X-Forwarded-UID", claimed)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatal("a claimed UID replaced missing kernel credentials")
	}

	path := filepath.Join(unixRuntime(t), socketName)
	raw, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: h, ConnContext: brokerConnContext}
	server.SetKeepAlivesEnabled(false)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(&quotaListener{UnixListener: raw, quotas: quotas})
	}()
	t.Cleanup(func() {
		_ = server.Close()
		<-done
	})

	client := unixClient(path)
	defer client.CloseIdleConnections()
	for _, expected := range []int{http.StatusNoContent, http.StatusTooManyRequests} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://broker.invalid/v1/responses", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Forwarded-UID", claimed)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != expected {
			t.Fatalf("claimed UID changed the actual peer quota: got %d, want %d", resp.StatusCode, expected)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("requests from beyond the real peer quota reached policy")
	}
}

func TestBrokerTransportReceivesUnixPeerUID(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("broker authorization requires a non-root controller")
	}
	const bearer = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	const body = `{"offline":true}`
	seen := make(chan uint32, 1)
	var keyReads atomic.Int32
	handler := brokertransport.New(func(_ context.Context, uid uint32, _ string, _ []byte) (brokerpolicy.Permit, error) {
		seen <- uid
		return brokerpolicy.Permit{}, brokerpolicy.ErrDenied
	}, brokerPeerUID, func() ([]byte, error) {
		keyReads.Add(1)
		return nil, brokerpolicy.ErrDenied
	})
	dir := unixRuntime(t)
	cancel, done := startBrokerListener(t, dir, handler)
	client := unixClient(filepath.Join(dir, socketName))
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://broker.invalid/v1/responses", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-UID", strconv.Itoa(os.Geteuid()+1))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || keyReads.Load() != 0 {
		t.Fatal("refused test reservation accessed provider credentials")
	}
	select {
	case uid := <-seen:
		if uid != uint32(os.Geteuid()) {
			t.Fatalf("reservation received UID %d, expected actual socket peer %d", uid, os.Geteuid())
		}
	default:
		t.Fatal("actual socket identity did not reach reservation")
	}
	cancel()
	waitStopped(t, done)
}
