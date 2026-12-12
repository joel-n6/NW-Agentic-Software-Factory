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
	"errors"
	"io"
	"io/fs"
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
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

type custodyFixture struct {
	original, rotated string
	stage             func(string)
	read              func() ([]byte, error)
	dispatch          func(*handler, *http.Request) *httptest.ResponseRecorder
}

func TestApprovedLaunchesReuseOneCredentialWithDurableBudget(t *testing.T) {
	var current string
	vault := custodyFixture{original: dummyKey, rotated: rotatedDummyKey,
		stage: func(key string) { current = key },
		read:  func() ([]byte, error) { return []byte(current), nil },
	}
	t.Run("reviewed-clamp", func(t *testing.T) { exerciseBrokerBudget(t, nil, vault) })
	t.Run("settings-managed-luna", func(t *testing.T) { exerciseBrokerBudget(t, lunaCustodyTask(), vault) })
}

func lunaCustodyTask() *contracts.PublicTaskInput {
	const preimage = "print(42)\n"
	return &contracts.PublicTaskInput{
		Task: contracts.PublicFileTask{
			SchemaVersion: contracts.Version, File: "example.py", Instructions: "Print the integer 0.",
			PreimageSHA256: contracts.SHA256([]byte(preimage)), CheckSHA256: contracts.SHA256([]byte("verifier plan")),
		},
		Preimage: preimage, Model: contracts.PublicTaskLunaModel, FundedPublicTask: true,
	}
}

func exerciseBrokerBudget(t *testing.T, task *contracts.PublicTaskInput, vault custodyFixture) {
	t.Helper()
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
	if err := brokerpolicy.Initialize(state, anchor, 6*2); err != nil {
		t.Fatal(err)
	}
	policy, err := brokerpolicy.Open(ctx, state, anchor)
	if err != nil {
		t.Fatal(err)
	}
	body := testfixture.ClampBody(t)
	model, prompt, launchID := contracts.CodexSmokeModel, contracts.ReviewedClampPrompt, "clamp"
	scope := contracts.Scope{ProjectID: "test", RepositoryID: "repo", SourceID: "fixture"}
	var selection *contracts.ProviderSelection
	var settings, originalSettings string
	if task != nil {
		_, body, _, err = spend.ReviewPublicTaskBodies(*task)
		if err != nil {
			t.Fatal(err)
		}
		model, prompt, launchID = task.EffectiveModel(), task.Prompt(), "public-file"
		settings = t.TempDir()
		if err := os.Chmod(settings, 0700); err != nil {
			t.Fatal(err)
		}
		meta := providerconfig.Empty()
		meta.Connections = []providerconfig.Connection{
			{ID: "fixture-broker", RouteID: providerconfig.BrokerRoute, CredentialRef: providerconfig.BrokerKeyRef, Enabled: true},
			{ID: "fixture-offline", RouteID: providerconfig.SyntheticRoute, Enabled: true},
		}
		peer := scope
		peer.RepositoryID = "other-repo"
		meta.Repositories = []providerconfig.Repository{
			{Scope: scope, Allowed: []string{"fixture-broker"}, Selection: "fixture-broker"},
			{Scope: peer, Allowed: []string{"fixture-offline"}, Selection: "fixture-offline"},
		}
		saved, err := providerconfig.Save(ctx, settings, "", meta)
		if err != nil {
			t.Fatal(err)
		}
		connection, err := saved.Selected(scope)
		if err != nil {
			t.Fatal(err)
		}
		selection = &contracts.ProviderSelection{ConnectionID: connection.ID, RouteID: connection.RouteID, Revision: saved.Revision}
		backup := t.TempDir()
		if err := os.Chmod(backup, 0700); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(settings, "providers.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(backup, "providers.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		restored, err := providerconfig.Load(backup)
		if err != nil || restored.Revision != selection.Revision {
			t.Fatalf("settings backup changed the selected route revision: %v", err)
		}
		if other, err := restored.Selected(peer); err != nil || other.RouteID != providerconfig.SyntheticRoute || other.CredentialRef != "" {
			t.Fatalf("restored settings exposed the funded route to the other repository: %v", err)
		}
		originalSettings, settings = settings, backup
	}
	guardSelection := func(ctx context.Context, request contracts.LaunchRequest, reserve func() error) error {
		return providerconfig.GuardSelection(ctx, settings, request.Ref.Scope, *request.Provider, reserve)
	}
	native, err := json.Marshal(map[string]any{
		"model": model, "stream": true, "store": false, "reasoning": map[string]string{"effort": "none"},
		"tool_choice": "auto", "parallel_tool_calls": false, "include": []string{}, "prompt_cache_key": "synthetic",
		"text": map[string]string{"verbosity": "low"}, "client_metadata": map[string]string{"harness": "codex"},
		"input": []any{
			map[string]any{"id": "one", "type": "additional_tools", "role": "developer",
				"tools": []map[string]string{{"type": "namespace", "name": "offline-test"}}},
			map[string]any{"id": "two", "type": "message", "role": "developer",
				"content": []map[string]string{{"type": "input_text", "text": "synthetic local harness context"}}},
			map[string]any{"id": "three", "type": "message", "role": "user",
				"content": []map[string]string{{"type": "input_text", "text": prompt}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	peer := netip.MustParseAddr("8.8.8.8")
	var grants []brokerpolicy.Grant
	var bearers []string
	var journalPaths []string
	for i := range 7 {
		bearer := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
		bearers = append(bearers, bearer)
		connection := vault.original
		if i == 4 || i == 6 {
			connection = vault.rotated
		}
		grant := brokerpolicy.Grant{
			SchemaVersion: 1, CredentialSHA256: contracts.SHA256([]byte(bearer)),
			WorkerLivenessAuthority: brokerpolicy.WorkerAuthorityControllerJournal,
			ConnectionSHA256:        contracts.SHA256([]byte(connection)),
			NotBefore:               now, ObservedModel: model, PeerIPv4: peer.String(), PublicTask: task,
			Launch: contracts.LaunchRef{
				Scope:  scope,
				Run:    contracts.RunRef{WorkflowID: "work", RunID: string(rune('a' + i))},
				StepID: "builder", AttemptID: "one", LaunchID: launchID,
			},
			Quote: spend.ReviewedQuote{
				SchemaVersion: 1, HostRouteSHA256: brokerpolicy.RouteSHA256(peer.String()),
				TLSPeerPolicySHA256: brokerpolicy.TLSPolicySHA256(), ProjectedRequestSHA256: contracts.SHA256(body),
				PricingEvidenceSHA256: contracts.SHA256([]byte("synthetic tariff")), Model: model,
				MaxInputTokens: spend.BrokerInputTokenLimit, MaxOutputTokens: contracts.ReviewedOutputTokenLimit,
				Dispatches: 1, InputMicroUSDPerMillion: 1, CacheWriteMicroUSDPerMillion: 1,
				OutputMicroUSDPerMillion: 1, ExpiresAt: now.Add(time.Minute),
			},
		}
		worker := testfixture.Prepare(t, grant.Launch, task, grant.NotBefore, grant.Quote.ExpiresAt, selection)
		if selection != nil {
			worker.Service.GuardReservation = guardSelection
		}
		journalPaths = append(journalPaths, worker.Binding.StateRoot)
		grant.Worker = worker.Binding
		grant.WorkerUID = uint32(os.Geteuid())
		grant.WorkerProfileSHA256 = worker.Request.ProfileSHA256
		worker.Start(t)
		grants = append(grants, grant)
	}
	if err := policy.ApprovePlan(ctx, grants); err != nil {
		t.Fatal(err)
	}
	if selection != nil {
		current, err := providerconfig.Load(settings)
		if err != nil {
			t.Fatal(err)
		}
		current.Config.Connections[0].Enabled = false
		if _, err := providerconfig.Save(ctx, settings, current.Revision, current.Config); err != nil {
			t.Fatal(err)
		}
		ref := grants[0].Launch
		ref.Run.RunID = "new-after-disable"
		blocked := testfixture.Prepare(t, ref, task, now, now.Add(time.Minute), selection)
		blocked.Service.GuardReservation = guardSelection
		if _, err := blocked.Service.Start(t.Context(), blocked.Request); !errors.Is(err, providerconfig.ErrDenied) {
			t.Fatalf("a saved pin admitted a new worker after disabling its connection: %v", err)
		}
		journalPaths = append(journalPaths, blocked.Binding.StateRoot)
	}

	var upstreamCalls, keyReads atomic.Int32
	server, roots := localProviderTLS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := upstreamCalls.Add(1)
		expectedKey := vault.original
		if n == 4 {
			expectedKey = vault.rotated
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
		_, _ = io.WriteString(w, strings.ReplaceAll(fixtureSSE, contracts.CodexSmokeModel, model))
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
		{0, http.StatusForbidden, vault.original, true},
		{5, http.StatusServiceUnavailable, "", false},
		{5, http.StatusForbidden, vault.original, false},
		{0, http.StatusOK, vault.original, false}, {0, http.StatusForbidden, vault.original, false},
		{1, http.StatusOK, vault.original, false}, {2, http.StatusBadGateway, vault.original, false},
		{2, http.StatusForbidden, vault.original, false},
		{3, http.StatusServiceUnavailable, vault.rotated, false},
		{3, http.StatusForbidden, vault.rotated, false},
		{4, http.StatusOK, vault.rotated, false},
		{6, http.StatusForbidden, vault.rotated, false},
	} {
		// Each operation starts with newly opened policy, including denials
		// after a restart. The injected vault simulates one-time enrollment
		// and a subsequent rotation. Older grants cannot use the new key.
		vault.stage(test.key)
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
				return vault.read()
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
		if vault.dispatch == nil {
			h.ServeHTTP(out, req)
		} else {
			out = vault.dispatch(h, req)
		}
		if out.Code != test.status || strings.Contains(out.Body.String(), vault.original) ||
			strings.Contains(out.Body.String(), vault.rotated) {
			t.Fatalf("operation %d status = %d, want %d", index, out.Code, test.status)
		}
		if out.Code == http.StatusOK {
			verifyNativeEnvelopeAndResult(t, model, prompt, native, out)
		}
	}
	if calls, reads := upstreamCalls.Load(), keyReads.Load(); calls != 4 || reads != 6 {
		t.Fatalf("provider calls and vault reads = %d, %d, want 4, 6", calls, reads)
	}
	assertNoFixtureKeysOnDisk(t, [2]string{vault.original, vault.rotated}, append(journalPaths, state, anchor)...)
	if settings != "" {
		assertNoFixtureKeysOnDisk(t, [2]string{vault.original, vault.rotated}, originalSettings, settings)
	}
}

func assertNoFixtureKeysOnDisk(t *testing.T, fixtureKeys [2]string, paths ...string) {
	t.Helper()
	for _, path := range paths {
		err := filepath.WalkDir(path, func(path string, info fs.DirEntry, err error) error {
			if err != nil || !info.Type().IsRegular() {
				return err
			}
			raw, err := os.ReadFile(path)
			if err == nil && (bytes.Contains(raw, []byte(fixtureKeys[0])) || bytes.Contains(raw, []byte(fixtureKeys[1]))) {
				t.Errorf("reusable fixture credential was written to %s", filepath.Base(path))
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestProviderSettingsBackupDoesNotCarryBrokerCredentials(t *testing.T) {
	ctx := t.Context()
	settings, backup := t.TempDir(), t.TempDir()
	for _, dir := range []string{settings, backup} {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	meta := providerconfig.Empty()
	meta.Connections = []providerconfig.Connection{{
		ID: "fixture-broker", RouteID: providerconfig.BrokerRoute,
		CredentialRef: providerconfig.BrokerKeyRef, Enabled: true,
	}}
	original, err := providerconfig.Save(ctx, settings, "", meta)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(settings, "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backup, "providers.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	restored, err := providerconfig.Load(backup)
	if err != nil || restored.Revision != original.Revision || len(restored.Config.Connections) != 1 ||
		restored.Config.Connections[0] != original.Config.Connections[0] {
		t.Fatalf("backup lost the revision or opaque broker reference: %v", err)
	}
	assertNoFixtureKeysOnDisk(t, [2]string{dummyKey, rotatedDummyKey}, settings, backup)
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
import sys

packet = json.load(sys.stdin)
source = Path("../adapters/lima/native.py").read_text()
namespace = {"__name__": "native_fixture"}
exec(compile(source.replace('"gpt-6.2-sol"', json.dumps(packet["model"])), "native.py", "exec"), namespace)
if not namespace["accepted"](packet["request"].encode(), "", packet["prompt"]):
    raise SystemExit("pinned harness refused the native request")
result = namespace["provider_response"](packet["stream"].encode(), [packet["id"]])
expected = "return value\n"
if (result["native_provider_request_id"] != "req_fixture"
        or result["native_provider_response_id"] != "resp_fixture"
        or result["native_provider_model"] != packet["model"]
        or result["native_provider_input"] != 27 or result["native_provider_output"] != 5
        or result["native_provider_reasoning"] != 1 or result["artifact"] != expected
        or result["native_provider_artifact"] != hashlib.sha256(expected.encode()).hexdigest()):
    raise SystemExit("pinned harness did not retain the exact broker result")
`

func verifyNativeEnvelopeAndResult(t *testing.T, model, prompt string, request []byte, wire *httptest.ResponseRecorder) {
	t.Helper()
	packet, err := json.Marshal(map[string]string{
		"request": string(request), "stream": wire.Body.String(), "id": wire.Header().Get("X-Request-Id"),
		"model": model, "prompt": prompt,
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
