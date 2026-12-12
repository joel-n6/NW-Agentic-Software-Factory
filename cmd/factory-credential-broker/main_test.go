package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/time/rate"
)

func TestBrokerCLICommands(t *testing.T) {
	route := runBrokerCLITest(t, "route", "8.8.8.8")
	if route.err != nil || route.stderr != "" {
		t.Fatalf("route preview failed: %v, %q", route.err, route.stderr)
	}
	want := map[string]string{"host_route_sha256": brokerpolicy.RouteSHA256("8.8.8.8"), "tls_peer_policy_sha256": brokerpolicy.TLSPolicySHA256()}
	var got map[string]string
	if json.Unmarshal([]byte(route.stdout), &got) != nil || len(got) != len(want) {
		t.Fatal("route preview must print only the two reviewed pins")
	}
	for field, value := range want {
		if got[field] != value {
			t.Errorf("route preview returned wrong %s", field)
		}
	}
	const marker = "synthetic-broker-argument-value"
	for _, args := range [][]string{
		{"route", "127.0.0.1:" + marker},
		{"serve"}, // A Go test executable can never be the installed broker.
		{"enroll", marker},
		{"read", marker},
		{"revoke", marker},
	} {
		result := runBrokerCLITest(t, args...)
		if result.err == nil || result.stdout != "" || strings.Contains(result.stderr, marker) {
			t.Fatalf("invalid or untrusted command unexpectedly succeeded or returned input: %q", args[0])
		}
	}
}

func TestWorkerUnitUsesTheWorkerIdentity(t *testing.T) {
	const request = `{"schema_version":1,"kind":"deterministic-fixture","runner_id":"runner","boot_id":"boot","issued_at":"2026-12-01T00:00:00Z","deadline":"2026-12-01T00:01:00Z","output_limit":1024,"fixture_seconds":4,"ref":{"run":{"run_id":"run","workflow_id":"workflow&name"},"scope":{"source_id":"fixture","project_id":"project","repository_id":"repo"},"launch_id":"launch","attempt_id":"attempt","step_id":"step"}}`
	var launch contracts.LaunchRequest
	if err := json.Unmarshal([]byte(request), &launch); err != nil {
		t.Fatal(err)
	}
	invocation, err := launch.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := printWorkerUnit(strings.NewReader(request), &output); err != nil || output.String() != invocation.UnitName+"\n" {
		t.Fatalf("unexpected worker unit: %q, %v", output.String(), err)
	}
	for _, invalid := range []string{"{}", request + request, strings.Repeat(" ", maxPlanBytes+1)} {
		output.Reset()
		if err := printWorkerUnit(strings.NewReader(invalid), &output); err == nil || output.Len() != 0 {
			t.Fatal("invalid request produced a worker unit")
		}
	}
}

type brokerCLIResult struct {
	stdout, stderr string
	err            error
}

func runBrokerCLITest(t *testing.T, args ...string) brokerCLIResult {
	t.Helper()
	command := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestBrokerCLIProcess$", "--"}, args...)...)
	command.Env = []string{"NW_FACTORY_BROKER_CLI_TEST=1"}
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	return brokerCLIResult{stdout.String(), stderr.String(), err}
}

func TestBrokerCLIProcess(t *testing.T) {
	if os.Getenv("NW_FACTORY_BROKER_CLI_TEST") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg != "--" {
			continue
		}
		if os.Getenv("NW_FACTORY_BROKER_CLI_BLOCKING_STDIN_TEST") == "1" {
			_, _ = io.WriteString(os.Stdout, "reading\n")
		}
		if err := runCommand(os.Args[i+1:]); err != nil {
			_, _ = io.WriteString(os.Stderr, err.Error()+"\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(2)
}

func TestWorkerUnitKeepsDefaultSignalsWhileStdinIsOpen(t *testing.T) {
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(signal.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBrokerCLIProcess$", "--", "unit")
			command.Env = []string{"NW_FACTORY_BROKER_CLI_TEST=1", "NW_FACTORY_BROKER_CLI_BLOCKING_STDIN_TEST=1"}
			input, err := command.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer input.Close()
			output, err := command.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			defer command.Wait()
			var marker [8]byte
			if _, err := io.ReadFull(output, marker[:]); err != nil || string(marker[:]) != "reading\n" {
				t.Fatalf("unit did not begin reading its still-open stdin: %v", err)
			}
			if err := command.Process.Signal(signal); err != nil {
				t.Fatal(err)
			}
			var exit *exec.ExitError
			err = command.Wait()
			if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != signal {
				t.Fatalf("unit did not stop on %s: %v", signal, err)
			}
		})
	}
}

func TestReadPlanRequiresExactPinnedUnambiguousArray(t *testing.T) {
	raw := []byte(`[{"schema_version":1}]`)
	pin := contracts.SHA256(raw)
	grants, err := readPlan(bytes.NewReader(raw), pin)
	if err != nil || len(grants) != 1 || grants[0].SchemaVersion != 1 {
		t.Fatalf("pinned contract could not be parsed: %v", err)
	}
	for _, bad := range [][]byte{
		[]byte(`[]`), []byte(`null`), []byte(`{"schema_version":1}`),
		[]byte(`[{"schema_version":1,"schema_version":1}]`), []byte(`[{"schema_version":1,"provider_key":"synthetic-value"}]`),
		[]byte(`[{"schema_version":1}] {}`),
		bytes.Repeat([]byte{' '}, maxPlanBytes+1),
	} {
		if _, err := readPlan(bytes.NewReader(bad), contracts.SHA256(bad)); err == nil {
			t.Fatalf("invalid plan accepted (size %d)", len(bad))
		}
	}
	if _, err := readPlan(bytes.NewReader(append(raw, '\n')), pin); err == nil {
		t.Fatal("byte mutation accepted against the original plan pin")
	}
}

func unixRuntime(t *testing.T) string {
	t.Helper()
	parent := os.TempDir()
	if runtime.GOOS == "darwin" {
		parent = "/private/tmp"
	}
	dir, err := os.MkdirTemp(parent, "factory-broker-sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestUnixListenerRecoversStaleSocketAndFencesConcurrentStart(t *testing.T) {
	dir := unixRuntime(t)
	path := filepath.Join(dir, socketName)
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("expected fixture stale socket: %v", err)
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	cancel, done := startBrokerListener(t, dir, handler)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0666 {
		t.Fatal("broker socket must use the mode supported by the private controller directory", err)
	}
	timer, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if err := serve(timer, dir, uint32(os.Geteuid()), handler, http.NotFoundHandler(), http.NotFoundHandler()); err == nil || !strings.Contains(err.Error(), "another broker") {
		t.Fatalf("second listener changed active endpoint: %v", err)
	}
	client := unixClient(path)
	defer client.CloseIdleConnections()
	resp, err := client.Get("http://broker.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unexpected listener status: %d", resp.StatusCode)
	}
	cancel()
	waitStopped(t, done)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket still present after shutdown: %v", err)
	}
	cancel, done = startBrokerListener(t, dir, handler)
	cancel()
	waitStopped(t, done)
}

func TestUnauthenticatedBurstIsBoundedBeforeAuthorization(t *testing.T) {
	calls := 0
	quotas := newPeerQuotas()
	quotas.global = rate.NewLimiter(0, 1)
	const uid = 42
	if !quotas.admit(uid, time.Now()) {
		t.Fatal("could not admit synthetic peer")
	}
	ctx := brokerConnContext(t.Context(), &quotaConn{uid: uid})
	h := quotas.limitRequests(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		http.Error(w, "unauthorized", http.StatusForbidden)
	}))
	for _, expected := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil))
		if w.Code != expected {
			t.Fatalf("expected %d, got %d", expected, w.Code)
		}
	}
	if calls != 1 {
		t.Fatal("limited requests must never reach policy or the ledger")
	}
}

func TestUnixListenerKeepsNonSocketAndCancelsHandlerOnShutdown(t *testing.T) {
	dir := unixRuntime(t)
	path := filepath.Join(dir, socketName)
	const fixture = "preserve occupied test file"
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := serve(t.Context(), dir, uint32(os.Geteuid()), http.NotFoundHandler(), http.NotFoundHandler(), http.NotFoundHandler()); err == nil {
		t.Fatal("occupied non-socket path accepted")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != fixture {
		t.Fatal("occupied file changed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	entered, released := make(chan struct{}), make(chan struct{})
	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(released)
	})
	cancel, done := startBrokerListener(t, dir, handler)
	client := unixClient(path)
	defer client.CloseIdleConnections()
	responded := make(chan error, 1)
	go func() {
		resp, err := client.Get("http://broker.invalid/")
		if resp != nil {
			resp.Body.Close()
		}
		responded <- err
	}()
	waitSignal(t, entered, "handler never received the request")
	cancel()
	waitStopped(t, done)
	waitSignal(t, released, "shutdown did not cancel the active request context")
	select {
	case err := <-responded:
		if err == nil {
			t.Fatal("connection returned a response after cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled client did not return")
	}
}

func startBrokerListener(t *testing.T, dir string, handler http.Handler) (context.CancelFunc, <-chan error) {
	t.Helper()
	return startBrokerEndpoints(t, dir, handler, http.NotFoundHandler(), http.NotFoundHandler())
}

func startBrokerEndpoints(t *testing.T, dir string, gateway, control, readiness http.Handler) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, dir, uint32(os.Geteuid()), gateway, control, readiness) }()
	path := filepath.Join(dir, readinessName)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("unix", path, 25*time.Millisecond)
		if err == nil {
			conn.Close()
			return cancel, done
		}
		select {
		case err := <-done:
			t.Fatalf("broker stopped before accepting connections: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("broker did not start")
	return nil, nil
}

func waitSignal(t *testing.T, signal <-chan struct{}, message string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal(message)
	}
}

func waitStopped(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("broker did not stop")
	}
}

func unixClient(path string) *http.Client {
	dialer := net.Dialer{Timeout: time.Second}
	return &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, state, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", path)
		}},
	}
}

func TestBrokerFencedDuringUpgrade(t *testing.T) {
	root := t.TempDir()
	if err := requireCompleteUpgrade(root); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "upgrade.pending")
	if err := os.WriteFile(marker, []byte("pending"), 0400); err != nil {
		t.Fatal(err)
	}
	if requireCompleteUpgrade(root) == nil || requireCompleteUpgrade(marker) == nil {
		t.Fatal("pending or unreadable upgrade allowed")
	}
}
