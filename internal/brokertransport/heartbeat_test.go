package brokertransport

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
)

const checkWorkerWait = `import hashlib
import json
from pathlib import Path
import runpy
import socket
import sys
import time
from types import SimpleNamespace

native = runpy.run_path(str(Path("../adapters/lima/native.py").resolve()))

class FixtureConnection(native["HostGateway"]):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(sys.argv[1])

gate_type = native["Gate"]
gate_type.relay.__globals__["HostGateway"] = FixtureConnection
gate = object.__new__(gate_type)
record = Path(sys.argv[2])
gate.server = SimpleNamespace(deadline=time.time() + 15, record=record, reviewed=True)

def fail(status):
    raise RuntimeError(f"native worker error {status}")

gate.send_error = fail
bearer = json.load(sys.stdin)
started = time.monotonic()
stream = gate.relay(b'{"offline":"heartbeat"}', "Bearer " + bearer)
if stream is None or time.monotonic() - started < 6:
    raise RuntimeError("native worker did not complete a reply delayed past its six-second receive timeout")
if (record / "gateway-status").read_text() != "200\n":
    raise RuntimeError("native worker did not receive exactly one final success status")
result = json.loads((record / "provider.json").read_bytes())
if result["native_provider_request_id"] != "req_fixture" or result["native_provider_model"] != native["MODEL"]:
    raise RuntimeError("native worker lost the verified provider correlation")
if result["native_provider_artifact"] != hashlib.sha256(b"return value\n").hexdigest():
    raise RuntimeError("native worker received the wrong artifact")
`

func TestNativeWorkerKeepsWaitingForVerifiedCompletion(t *testing.T) {
	const longWait = 6500 * time.Millisecond
	t.Run("slow reservation", func(t *testing.T) {
		t.Parallel()
		checkNativeWorkerWait(t, longWait, 0)
	})
	t.Run("slow provider", func(t *testing.T) {
		t.Parallel()
		checkNativeWorkerWait(t, 0, longWait)
	})
}

func checkNativeWorkerWait(t *testing.T, reservationWait, providerWait time.Duration) {
	t.Helper()
	// The Unix socket must fit macOS's path limit, even under a long test name.
	dir, err := os.MkdirTemp("/tmp", "factory-broker-wire-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "relay.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var admissions, reserved, keyReads, dialed atomic.Int32
	peer := netip.MustParseAddr("8.8.8.8")
	provider, roots := localProviderTLS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dialed.Add(1)
		timer := time.NewTimer(providerWait)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
		case <-timer.C:
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-Id", "req_fixture")
			_, _ = io.WriteString(w, fixtureSSE)
		}
	}))
	transport := providerTransport(peer).(*http.Transport)
	transport.TLSClientConfig.RootCAs = roots
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != providerAddr {
			return nil, errProvider
		}
		return (&net.Dialer{}).DialContext(ctx, network, provider.Listener.Addr().String())
	}
	h := &handler{
		peerUID: fixturePeerUID,
		reserve: func(ctx context.Context, _ uint32, bearer string, envelope []byte) (brokerpolicy.Permit, error) {
			if bearer != dummyBearer || string(envelope) != `{"offline":"heartbeat"}` {
				return brokerpolicy.Permit{}, brokerpolicy.ErrDenied
			}
			admissions.Add(1)
			timer := time.NewTimer(reservationWait)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return brokerpolicy.Permit{}, ctx.Err()
			case <-timer.C:
				reserved.Add(1)
			}
			permit := permitForTest()
			permit.ExpiresAt = time.Now().Add(12 * time.Second)
			return permit, nil
		},
		readKey: func() ([]byte, error) {
			keyReads.Add(1)
			if reserved.Load() != 1 {
				t.Error("broker read the key before authorization completed")
			}
			return []byte(dummyKey), nil
		},
		upstream: func(netip.Addr) http.RoundTripper {
			return transport
		},
	}
	server := &http.Server{Handler: h, ReadHeaderTimeout: 2 * time.Second, WriteTimeout: 14 * time.Second}
	server.SetKeepAlivesEnabled(false)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 16*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "python3", "-I", "-S", "-c", checkWorkerWait, socket, dir)
	cmd.Stdin = strings.NewReader(`"` + dummyBearer + `"`)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native worker waiting for broker: %v: %s", err, output)
	}
	if admissions.Load() != 1 || reserved.Load() != 1 || keyReads.Load() != 1 || dialed.Load() != 1 {
		t.Fatal("heartbeat changed the exact number of authorization, key or provider operations")
	}
	statusData, err := os.ReadFile(filepath.Join(dir, "provider.json"))
	if err != nil || !json.Valid(statusData) || strings.Contains(string(statusData), dummyKey) {
		t.Fatal("invalid or unredacted native provider record")
	}
}
