package brokertransport

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy/testfixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

func TestApprovedLaunchesReuseOneCredentialWithDurableBudget(t *testing.T) {
	ctx := context.Background()
	state, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	// The synthetic tariff charges one micro-USD per million tokens. The
	// broker rounds up each full-context request to two micro-USD.
	anchor, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(anchor, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := brokerpolicy.Initialize(state, anchor, 5*2); err != nil {
		t.Fatal(err)
	}
	policy, err := brokerpolicy.Open(ctx, state, anchor)
	if err != nil {
		t.Fatal(err)
	}
	body := testfixture.ClampBody(t)
	native, err := json.Marshal(map[string]any{
		"model": contracts.CodexSmokeModel, "stream": true, "store": false, "reasoning": map[string]string{"effort": "none"},
		"tool_choice": "auto", "parallel_tool_calls": false, "include": []string{}, "prompt_cache_key": "synthetic",
		"text": map[string]string{"verbosity": "low"}, "client_metadata": map[string]string{"harness": "codex"},
		"input": []any{
			map[string]any{"id": "one", "type": "additional_tools", "role": "developer",
				"tools": []map[string]string{{"type": "namespace", "name": "offline-test"}}},
			map[string]any{"id": "two", "type": "message", "role": "developer",
				"content": []map[string]string{{"type": "input_text", "text": "synthetic local harness context"}}},
			map[string]any{"id": "three", "type": "message", "role": "user",
				"content": []map[string]string{{"type": "input_text", "text": contracts.ReviewedClampPrompt}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	peer := netip.MustParseAddr("8.8.8.8")
	var grants []brokerpolicy.Grant
	var bearers []string
	for i := range 6 {
		bearer := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
		bearers = append(bearers, bearer)
		connection := dummyKey
		if i >= 4 {
			connection = rotatedDummyKey
		}
		grant := brokerpolicy.Grant{
			SchemaVersion: 1, CredentialSHA256: contracts.SHA256([]byte(bearer)),
			WorkerLivenessAuthority: brokerpolicy.WorkerAuthorityControllerJournal,
			ConnectionSHA256:        contracts.SHA256([]byte(connection)),
			NotBefore:               now, ObservedModel: contracts.CodexSmokeModel, PeerIPv4: peer.String(),
			Launch: contracts.LaunchRef{
				Scope:  contracts.Scope{ProjectID: "test", RepositoryID: "repo", SourceID: "fixture"},
				Run:    contracts.RunRef{WorkflowID: "work", RunID: string(rune('a' + i))},
				StepID: "builder", AttemptID: "one", LaunchID: "clamp",
			},
			Quote: spend.ReviewedQuote{
				SchemaVersion: 1, HostRouteSHA256: brokerpolicy.RouteSHA256(peer.String()),
				TLSPeerPolicySHA256: brokerpolicy.TLSPolicySHA256(), ProjectedRequestSHA256: contracts.SHA256(body),
				PricingEvidenceSHA256: contracts.SHA256([]byte("synthetic tariff")), Model: contracts.CodexSmokeModel,
				MaxInputTokens: spend.BrokerInputTokenLimit, MaxOutputTokens: contracts.ReviewedOutputTokenLimit,
				Dispatches: 1, InputMicroUSDPerMillion: 1, CacheWriteMicroUSDPerMillion: 1,
				OutputMicroUSDPerMillion: 1, ExpiresAt: now.Add(time.Minute),
			},
		}
		worker := testfixture.Prepare(t, grant.Launch, nil, grant.NotBefore, grant.Quote.ExpiresAt)
		grant.Worker = worker.Binding
		grant.WorkerUID = uint32(os.Geteuid())
		grant.WorkerProfileSHA256 = worker.Request.ProfileSHA256
		worker.Start(t)
		grants = append(grants, grant)
	}
	if err := policy.ApprovePlan(ctx, grants); err != nil {
		t.Fatal(err)
	}

	var upstreamCalls, keyReads atomic.Int32
	server, roots := localProviderTLS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := upstreamCalls.Add(1)
		expectedKey := dummyKey
		if n == 4 {
			expectedKey = rotatedDummyKey
		}
		got, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(got, body) || r.TLS.ServerName != providerHost || r.Host != providerAddr ||
			r.Header.Get("Authorization") != "Bearer "+expectedKey || !dispatchID.MatchString(r.Header.Get("X-Client-Request-Id")) {
			t.Error("unexpected synthetic TLS provider request")
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req_fixture")
		if n == 3 {
			// The request reached the TLS upstream. Its incomplete response
			// cannot authorize a replay or release the reservation.
			_, _ = io.WriteString(w, "data: incomplete\n\n")
			return
		}
		_, _ = io.WriteString(w, fixtureSSE)
	}))
	testTransport := providerTransport(peer).(*http.Transport)
	testTransport.TLSClientConfig.RootCAs = roots
	testTransport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != providerAddr {
			return nil, errProvider
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}

	for index, test := range []struct {
		launch   int
		status   int
		key      string
		wrongUID bool
	}{
		{0, http.StatusForbidden, dummyKey, true},
		{0, http.StatusOK, dummyKey, false}, {0, http.StatusForbidden, dummyKey, false},
		{1, http.StatusOK, dummyKey, false}, {2, http.StatusBadGateway, dummyKey, false},
		{2, http.StatusForbidden, dummyKey, false},
		{3, http.StatusServiceUnavailable, rotatedDummyKey, false},
		{3, http.StatusForbidden, dummyKey, false},
		{4, http.StatusOK, rotatedDummyKey, false},
		{5, http.StatusForbidden, rotatedDummyKey, false},
	} {
		// Each operation starts with newly opened policy, including denials
		// after a restart. The injected vault simulates one-time enrollment
		// and a subsequent rotation. Older grants cannot use the new key.
		reopened, err := brokerpolicy.Open(ctx, state, anchor)
		if err != nil {
			t.Fatal(err)
		}
		uid := uint32(os.Geteuid())
		if test.wrongUID {
			uid++
		}
		h := &handler{
			reserve: reopened.Authorize,
			peerUID: func(context.Context) (uint32, bool) { return uid, true },
			readKey: func() ([]byte, error) {
				keyReads.Add(1)
				return []byte(test.key), nil
			},
			upstream: func(pinned netip.Addr) http.RoundTripper {
				if pinned != peer {
					t.Fatal("approval returned a different provider peer")
				}
				return testTransport
			},
		}
		req := httptest.NewRequest(http.MethodPost, providerPath, bytes.NewReader(native))
		req.Header.Set("Authorization", "Bearer "+bearers[test.launch])
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != test.status || strings.Contains(out.Body.String(), dummyKey) ||
			strings.Contains(out.Body.String(), rotatedDummyKey) {
			t.Fatalf("operation %d status = %d, want %d", index, out.Code, test.status)
		}
		if out.Code == http.StatusOK {
			verifyNativeEnvelopeAndResult(t, native, out)
		}
	}
	if calls, reads := upstreamCalls.Load(), keyReads.Load(); calls != 4 || reads != 5 {
		t.Fatalf("provider calls and vault reads = %d, %d, want 4, 5", calls, reads)
	}
}

func localProviderTLS(t *testing.T, endpoint http.Handler) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{providerHost},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Minute),
		BasicConstraintsValid: true, IsCA: true,
		KeyUsage:    x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	server := httptest.NewUnstartedServer(endpoint)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, roots
}

const validateNativeWire = `import hashlib
import json
from pathlib import Path
import runpy
import sys

native = runpy.run_path(str(Path("../adapters/lima/native.py").resolve()))
packet = json.load(sys.stdin)
if not native["accepted"](packet["request"].encode(), "", native["CLAMP_PROMPT"]):
    raise SystemExit("pinned harness refused the native request")
result = native["provider_response"](packet["stream"].encode(), [packet["id"]])
expected = "return value\n"
if (result["native_provider_request_id"] != "req_fixture"
        or result["native_provider_response_id"] != "resp_fixture"
        or result["native_provider_model"] != native["MODEL"]
        or result["native_provider_input"] != 27 or result["native_provider_output"] != 5
        or result["native_provider_reasoning"] != 1 or result["artifact"] != expected
        or result["native_provider_artifact"] != hashlib.sha256(expected.encode()).hexdigest()):
    raise SystemExit("pinned harness did not retain the exact broker result")
`

func verifyNativeEnvelopeAndResult(t *testing.T, request []byte, wire *httptest.ResponseRecorder) {
	t.Helper()
	packet, err := json.Marshal(map[string]string{
		"request": string(request), "stream": wire.Body.String(), "id": wire.Header().Get("X-Request-Id"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-I", "-S", "-c", validateNativeWire)
	cmd.Stdin = bytes.NewReader(packet)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native worker wire compatibility: %v: %s", err, output)
	}
}
