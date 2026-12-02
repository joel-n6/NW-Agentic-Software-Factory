package spend

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

const syntheticBody = `{"model":"synthetic","input":"fixture","max_output_tokens":8,"tools":[]}`

func testPool(t *testing.T, cap int64) (string, Pool) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "pool")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	pool, err := Init(root, cap)
	if err != nil {
		t.Fatal(err)
	}
	return root, pool
}

func testGrant(pool Pool, tag byte, amount int64) (Grant, string) {
	key := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{tag}, 32))
	now := time.Now().UTC()
	return Grant{SchemaVersion: version, Pool: pool,
		Launch: contracts.LaunchRef{Scope: contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "local"},
			Run: contracts.RunRef{WorkflowID: "synthetic", RunID: "run"}, StepID: "gateway",
			AttemptID: fmt.Sprintf("attempt-%d", tag), LaunchID: "launch"},
		Route: route, Model: "synthetic", CredentialSHA256: contracts.SHA256([]byte(key)),
		RequestSHA256: contracts.SHA256([]byte(syntheticBody)), RequestBytes: len(syntheticBody),
		PricingBasisSHA256: contracts.SHA256([]byte("Synthetic pricing fixture only")),
		WorstCaseMicroUSD:  amount, NotBefore: now.Add(-time.Second), ExpiresAt: now.Add(time.Minute),
	}, key
}

func request(ctx context.Context, key, body string) *http.Request {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, callback, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	return req
}

func check(h http.Handler, req *http.Request) int {
	r := httptest.NewRecorder()
	h.ServeHTTP(r, req)
	return r.Code
}

func newTestAuthorizer(t *testing.T, path string, g Grant) http.Handler {
	t.Helper()
	h, err := NewAuthorizer(t.Context(), path, g)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestReviewedDigestMustSelectPricedModel(t *testing.T) {
	root, pool := testPool(t, 1)
	g, key := testGrant(pool, 1, 1)
	for _, body := range []string{
		`{"model":"another","nested":{"model":"synthetic"}}`,
		`{"model":"synthetic","model":"synthetic"}`, `{"MODEL":"synthetic"}`, `{}`, `{"model":"synthetic"} {}`,
	} {
		g.RequestSHA256, g.RequestBytes = contracts.SHA256([]byte(body)), len(body)
		if got := check(newTestAuthorizer(t, root, g), request(t.Context(), key, body)); got != http.StatusForbidden {
			t.Fatalf("ambiguous or mismatched priced model returned %d", got)
		}
	}
	body := `{"client_metadata":{"x-codex-turn-metadata":"fixture"},"model":"synthetic"}`
	g.RequestSHA256, g.RequestBytes = contracts.SHA256([]byte(body)), len(body)
	if got := check(newTestAuthorizer(t, root, g), request(t.Context(), key, body)); got != http.StatusNoContent {
		t.Fatalf("native JSON with reviewed model returned %d", got)
	}
}

func TestExactRequestAndIndependentCredentialBeforeReservation(t *testing.T) {
	root, pool := testPool(t, 10)
	g, key := testGrant(pool, 1, 4)
	h := newTestAuthorizer(t, root, g)
	for name, change := range map[string]func(*http.Request){
		"method": func(r *http.Request) { r.Method = http.MethodGet },
		"route":  func(r *http.Request) { r.URL.Path = "/permit/other" },
		"query":  func(r *http.Request) { r.RequestURI += "?unused=1" },
		"caller attribution": func(r *http.Request) {
			r.Header.Del("Authorization")
			r.Header.Set("X-Factory-Run", g.Launch.Run.RunID)
		},
		"duplicate auth": func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+key) },
		"compression":    func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") },
		"wrong type":     func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
	} {
		t.Run(name, func(t *testing.T) {
			req := request(t.Context(), key, syntheticBody)
			change(req)
			if got := check(h, req); got != http.StatusForbidden {
				t.Fatalf("unreviewed request returned %d", got)
			}
		})
	}
	if got := check(h, request(t.Context(), key, strings.Replace(syntheticBody, "fixture", "changed", 1))); got != http.StatusForbidden {
		t.Fatalf("equal-size changed body returned %d", got)
	}
	if got := check(h, request(t.Context(), key, syntheticBody)); got != http.StatusNoContent {
		t.Fatalf("valid request was not reserved: %d", got)
	}
	// Treat the allow as a lost reply. Its reservation survives a new process
	// and neither the launch nor its scoped credential can be consumed again.
	for name, grant := range map[string]Grant{
		"exact":             g,
		"retargeted bearer": func() Grant { other := g; other.Launch.AttemptID = "other"; return other }(),
	} {
		if got := check(newTestAuthorizer(t, root, grant), request(t.Context(), key, syntheticBody)); got != http.StatusConflict {
			t.Fatalf("%s duplicate reservation returned %d", name, got)
		}
	}
	other, changed := testGrant(pool, 2, 4)
	other.Launch = g.Launch
	if got := check(newTestAuthorizer(t, root, other), request(t.Context(), changed, syntheticBody)); got != http.StatusConflict {
		t.Fatalf("rotating the credential reopened the launch: %d", got)
	}
}

func TestLostAndCorruptStateFailClosed(t *testing.T) {
	root, pool := testPool(t, 10)
	g, key := testGrant(pool, 1, 7)
	h := newTestAuthorizer(t, root, g)
	if got := check(h, request(t.Context(), key, syntheticBody)); got != http.StatusNoContent {
		t.Fatalf("initial reservation returned %d", got)
	}
	next, nextKey := testGrant(pool, 2, 1)
	nextServer := newTestAuthorizer(t, root, next)
	if err := os.WriteFile(filepath.Join(root, ledgerName), []byte(`{"reservations":[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := check(nextServer, request(t.Context(), nextKey, syntheticBody)); got != http.StatusServiceUnavailable {
		t.Fatalf("corrupt ledger allowed authorization: %d", got)
	}
	if err := os.Remove(filepath.Join(root, ledgerName)); err != nil {
		t.Fatal(err)
	}
	if got := check(nextServer, request(t.Context(), nextKey, syntheticBody)); got != http.StatusServiceUnavailable {
		t.Fatalf("missing ledger allowed authorization: %d", got)
	}
	if _, err := NewAuthorizer(t.Context(), root, next); err == nil {
		t.Fatal("restart recreated the lost ledger")
	}
	if _, err := Init(root, 10); err == nil {
		t.Fatal("init reused the missing pool's lock")
	}
	different, newPool := testPool(t, 10)
	if newPool == pool {
		t.Fatal("fresh pool reused old identity")
	}
	if _, err := NewAuthorizer(t.Context(), different, next); err == nil {
		t.Fatal("old grant accepted replacement pool")
	}
}

func TestExpiryDuringDurableWriteRetainsReservation(t *testing.T) {
	root, pool := testPool(t, 1)
	g, key := testGrant(pool, 1, 1)
	launch, err := contracts.Digest(g.Launch)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := contracts.Digest(g)
	if err != nil {
		t.Fatal(err)
	}
	observed := g.NotBefore
	now := func() time.Time {
		current := observed
		observed = g.ExpiresAt
		return current
	}
	if err := g.reserve(t.Context(), root, now, launch, grant, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expiry during persistence returned %v", err)
	}
	if got := check(newTestAuthorizer(t, root, g), request(t.Context(), key, syntheticBody)); got != http.StatusConflict {
		t.Fatalf("expired dispatch lost its reservation: %d", got)
	}
}

func TestContendedLockAndExpiredGrantCannotReserve(t *testing.T) {
	root, pool := testPool(t, 10)
	g, key := testGrant(pool, 1, 10)
	h := newTestAuthorizer(t, root, g)
	lock, err := os.OpenFile(filepath.Join(root, lockName), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if got := check(h, request(ctx, key, syntheticBody)); got != http.StatusServiceUnavailable {
		t.Fatalf("expired lock wait returned %d", got)
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	past, pastKey := testGrant(pool, 2, 10)
	past.NotBefore, past.ExpiresAt = time.Now().UTC().Add(-time.Minute), time.Now().UTC().Add(-time.Second)
	if got := check(newTestAuthorizer(t, root, past), request(t.Context(), pastKey, syntheticBody)); got != http.StatusServiceUnavailable {
		t.Fatalf("expired grant returned %d", got)
	}
	if got := check(h, request(t.Context(), key, syntheticBody)); got != http.StatusNoContent {
		t.Fatalf("failed attempts reduced available capacity: %d", got)
	}
}

type childInput struct {
	Path   string
	Grant  Grant
	Bearer string
}

func TestReservationChildProcess(t *testing.T) {
	if os.Getenv("FACTORY_SPEND_TEST_CHILD") != "1" {
		return
	}
	var input childInput
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
		t.Fatal(err)
	}
	h := newTestAuthorizer(t, input.Path, input.Grant)
	fmt.Fprintln(os.Stdout, check(h, request(t.Context(), input.Bearer, syntheticBody)))
	os.Exit(0)
}

func TestIndependentProcessesCannotExceedSharedPool(t *testing.T) {
	path, pool := testPool(t, 12)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	call := func(g Grant, key string) (int, error) {
		body, err := json.Marshal(childInput{path, g, key})
		if err != nil {
			return 0, err
		}
		command := exec.CommandContext(ctx, executable, "-test.run=^TestReservationChildProcess$")
		command.Env = append(os.Environ(), "FACTORY_SPEND_TEST_CHILD=1", "GORACE=atexit_sleep_ms=0")
		command.Stdin = bytes.NewReader(body)
		raw, err := command.CombinedOutput()
		if err != nil {
			return 0, fmt.Errorf("child authorization failed: %w (%s)", err, raw)
		}
		return strconv.Atoi(strings.TrimSpace(string(raw)))
	}

	var wg sync.WaitGroup
	type outcome struct {
		status int
		err    error
	}
	results := make([]outcome, 10)
	for i := range results {
		wg.Go(func() {
			g, key := testGrant(pool, byte(i+1), 6)
			results[i].status, results[i].err = call(g, key)
		})
	}
	wg.Wait()
	allowed := 0
	for _, result := range results {
		if result.err != nil {
			t.Fatal(result.err)
		}
		switch result.status {
		case http.StatusNoContent:
			allowed++
		case http.StatusTooManyRequests:
		default:
			t.Fatalf("unexpected status %d", result.status)
		}
	}
	if allowed != 2 {
		t.Fatalf("two paid-equivalent reservations fit, got %d admits", allowed)
	}
	fresh, newKey := testGrant(pool, 20, 1)
	if status, err := call(fresh, newKey); err != nil || status != http.StatusTooManyRequests {
		t.Fatalf("restart reopened exhausted budget: %d %v", status, err)
	}
}

func TestConcurrentCopiesOfOnePermitReserveOnce(t *testing.T) {
	path, pool := testPool(t, 10)
	g, key := testGrant(pool, 1, 1)
	h := newTestAuthorizer(t, path, g)
	results := make(chan int, 12)
	var workers sync.WaitGroup
	for range cap(results) {
		workers.Go(func() { results <- check(h, request(t.Context(), key, syntheticBody)) })
	}
	workers.Wait()
	close(results)
	allowed := 0
	for status := range results {
		switch status {
		case http.StatusNoContent:
			allowed++
		case http.StatusConflict:
		default:
			t.Fatalf("unexpected duplicate status %d", status)
		}
	}
	if allowed != 1 {
		t.Fatalf("same one-use permit authorized %d dispatches", allowed)
	}
}
