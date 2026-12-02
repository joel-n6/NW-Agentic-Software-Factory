package spend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func testPending(t *testing.T, path string, grant Grant, wait time.Duration) *PendingAuthorizer {
	t.Helper()
	grant.RequestSHA256, grant.RequestBytes = "", 0
	enrollment := PendingEnrollment{HostRouteSHA256: contracts.SHA256([]byte("checked route")), Terms: grant}
	h, err := NewPendingAuthorizer(t.Context(), path, enrollment, wait)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func currentPending(t *testing.T, h http.Handler) (PendingRequest, []byte) {
	t.Helper()
	for until := time.Now().Add(time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
		response := httptest.NewRecorder()
		h.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/pending", nil))
		if response.Code == http.StatusOK {
			var review struct {
				Request PendingRequest `json:"request"`
				Body    []byte         `json:"body_base64"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &review); err != nil {
				t.Fatal(err)
			}
			return review.Request, review.Body
		}
		if response.Code != http.StatusNotFound {
			t.Fatalf("unexpected review status %d", response.Code)
		}
	}
	t.Fatal("callback never became reviewable")
	return PendingRequest{}, nil
}

func approve(t *testing.T, h http.Handler, review PendingRequest) int {
	t.Helper()
	body, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/approve", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return check(h, r)
}

func readLedger(t *testing.T, path string) ledger {
	t.Helper()
	f, err := os.Open(filepath.Join(path, ledgerName))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var state ledger
	if err := decodePrivate(f, &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestPendingReviewBindsExactBytesAndScope(t *testing.T) {
	root, pool := testPool(t, 3)
	g, key := testGrant(pool, 1, 1)
	p := testPending(t, root, g, ReviewWindow)
	reviewer := p.ReviewHandler()
	original := " " + syntheticBody + "\n"
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		p.ServeHTTP(response, request(t.Context(), key, original))
		close(done)
	}()
	review, body := currentPending(t, reviewer)
	if string(body) != original || review.Launch != g.Launch ||
		review.RequestSHA256 != contracts.SHA256(body) || review.RequestBytes != len(body) ||
		review.HostRouteSHA256 != p.enrollment.HostRouteSHA256 || !contracts.IsDigest(review.CallbackID) {
		t.Fatalf("review did not return exact bytes and trusted scope: %+v", review)
	}
	if got := check(p, httptest.NewRequest(http.MethodGet, "/pending", nil)); got != http.StatusForbidden {
		t.Fatalf("TCP callback exposed reviewer, status %d", got)
	}
	for label, mutate := range map[string]func(*PendingRequest){
		"callback": func(r *PendingRequest) { r.CallbackID = strings.Repeat("a", 64) },
		"route":    func(r *PendingRequest) { r.HostRouteSHA256 = strings.Repeat("b", 64) },
		"attempt":  func(r *PendingRequest) { r.Launch.AttemptID = "foreign" },
		"body":     func(r *PendingRequest) { r.RequestSHA256 = strings.Repeat("c", 64) },
		"bytes":    func(r *PendingRequest) { r.RequestBytes++ },
		"deadline": func(r *PendingRequest) { r.ExpiresAt = r.ExpiresAt.Add(time.Second) },
	} {
		changed := review
		mutate(&changed)
		if got := approve(t, reviewer, changed); got != http.StatusConflict {
			t.Fatalf("%s change returned %d", label, got)
		}
	}
	if got := readLedger(t, root); len(got.Pending) != 1 || len(got.Reservations) != 0 {
		t.Fatalf("review was exposed before the durable fence or charged early: %+v", got)
	}
	if got := check(p, request(t.Context(), key, original+" ")); got != http.StatusConflict {
		t.Fatalf("concurrent callback replaced the pending body: %d", got)
	}
	if got := approve(t, reviewer, review); got != http.StatusNoContent {
		t.Fatalf("approval failed: %d", got)
	}
	<-done
	if response.Code != http.StatusNoContent || response.Header().Get("X-Factory-Dispatch-Id") != review.CallbackID {
		t.Fatalf("exact callback did not publish its durable dispatch: status=%d", response.Code)
	}
	// Treat delivery of this response as unknown. A restart cannot replay
	// the approval or reauthorize either the exact or changed ingress.
	p = testPending(t, root, g, ReviewWindow)
	if got := approve(t, p.ReviewHandler(), review); got != http.StatusConflict {
		t.Fatalf("restart reaccepted the approval: %d", got)
	}
	for _, body := range []string{original, syntheticBody} {
		if got := check(p, request(t.Context(), key, body)); got != http.StatusConflict {
			t.Fatalf("restart reopened the callback: %d", got)
		}
	}
	if got := readLedger(t, root); len(got.Pending) != 1 || len(got.Reservations) != 1 {
		t.Fatalf("uncertain delivery must retain the full reservation: %+v", got)
	}
}

func TestUnapprovedCallbackKeepsDurableFence(t *testing.T) {
	for _, mode := range []string{"timeout", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			root, pool := testPool(t, 5)
			g, key := testGrant(pool, 1, 1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := testPending(t, root, g, 250*time.Millisecond)
			result := make(chan int, 1)
			go func() { result <- check(p, request(ctx, key, syntheticBody)) }()
			review, _ := currentPending(t, p.ReviewHandler())
			if mode == "canceled" {
				cancel()
			}
			if got := <-result; got != http.StatusForbidden {
				t.Fatalf("unapproved original callback returned %d", got)
			}
			if got := approve(t, p.ReviewHandler(), review); got != http.StatusConflict {
				t.Fatalf("late approval returned %d", got)
			}
			if got := check(p.ReviewHandler(), httptest.NewRequest(http.MethodGet, "/pending", nil)); got != http.StatusNotFound {
				t.Fatalf("expired body was retained in review handler: %d", got)
			}
			p = testPending(t, root, g, ReviewWindow)
			if got := check(p, request(t.Context(), key, syntheticBody+" ")); got != http.StatusConflict {
				t.Fatalf("changed body replaced abandoned review: %d", got)
			}
			// A different identity sharing either the launch or credential
			// cannot bypass the durable fence through the static authorizer.
			reused, _ := testGrant(pool, 2, 1)
			reused.CredentialSHA256 = g.CredentialSHA256
			for _, grant := range []Grant{g, reused} {
				if got := check(newTestAuthorizer(t, root, grant), request(t.Context(), key, syntheticBody)); got != http.StatusConflict {
					t.Fatalf("static grant bypassed pending fence: %d", got)
				}
			}
			if got := readLedger(t, root); len(got.Pending) != 1 || len(got.Reservations) != 0 {
				t.Fatalf("abandoned callback acquired a reservation: %+v", got)
			}
		})
	}
}

func TestPendingRefusesInvalidIngressWithoutConsumingFence(t *testing.T) {
	root, pool := testPool(t, 2)
	g, key := testGrant(pool, 1, 1)
	p := testPending(t, root, g, ReviewWindow)
	for _, body := range []string{
		`{"model":"different"}`, `{"model":"synthetic","model":"different"}`,
		`{"model":"synthetic","metadata":{"limit":1,"limit":2}}`,
		strings.Repeat("x", maxRequest+1),
	} {
		if got := check(p, request(t.Context(), key, body)); got != http.StatusForbidden {
			t.Fatalf("invalid request returned %d", got)
		}
	}
	for _, header := range []string{"X-Client-Request-Id", "X-Factory-Dispatch-Id"} {
		req := request(t.Context(), key, syntheticBody)
		req.Header.Set(header, strings.Repeat("a", 64))
		response := httptest.NewRecorder()
		p.ServeHTTP(response, req)
		if response.Code != http.StatusForbidden || response.Header().Get("X-Factory-Dispatch-Id") != "" {
			t.Fatalf("caller-supplied %s passed callback: %d", header, response.Code)
		}
	}
	if got := readLedger(t, root); len(got.Pending) != 0 || len(got.Reservations) != 0 {
		t.Fatalf("invalid requests consumed state: %+v", got)
	}
}

func TestPendingReservationUsesEarlierDeadline(t *testing.T) {
	for _, tc := range []struct {
		name       string
		grantFirst bool
		write      bool
	}{
		{name: "pending expired before reserve"},
		{name: "pending expires during durable write", write: true},
		{name: "grant expires during durable write", grantFirst: true, write: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, pool := testPool(t, 1)
			g, _ := testGrant(pool, 1, 1)
			expiry := g.NotBefore.Add(time.Second)
			pendingExpiry := expiry
			if tc.grantFirst {
				g.ExpiresAt = expiry
				pendingExpiry = pendingExpiry.Add(time.Second)
			}
			launch, err := contracts.Digest(g.Launch)
			if err != nil {
				t.Fatal(err)
			}
			fence := pendingFence{
				LaunchSHA256: launch, CredentialSHA256: g.CredentialSHA256,
				ReviewSHA256: contracts.SHA256([]byte("reviewed callback")), ExpiresAt: pendingExpiry,
			}
			if err := fence.record(t.Context(), root, pool); err != nil {
				t.Fatal(err)
			}
			observed := expiry
			want := 0
			if tc.write {
				observed = expiry.Add(-time.Nanosecond)
				want = 1
			}
			now := func() time.Time {
				at := observed
				observed = expiry
				return at
			}
			// No context deadline fires here. The wall clock crosses exactly
			// the effective deadline between the two ledger checks.
			grantDigest := contracts.SHA256([]byte("reviewed grant"))
			if err := g.reserve(t.Context(), root, now, launch, grantDigest, &fence); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("expired pending dispatch returned %v", err)
			}
			state := readLedger(t, root)
			if len(state.Pending) != 1 || len(state.Reservations) != want {
				t.Fatalf("deadline must preserve the fence and any durable reservation: %+v", state)
			}
			if tc.write && state.Reservations[0].AmountMicroUSD != g.WorstCaseMicroUSD {
				t.Fatal("expired dispatch released part of its reservation")
			}
		})
	}
}

func TestOwnerReviewChecksWallClockBeforeTimerFires(t *testing.T) {
	review := PendingRequest{ExpiresAt: time.Now().UTC().Add(-time.Second)}
	p := &PendingAuthorizer{current: &pendingReview{
		request: review, body: []byte(syntheticBody), ctx: t.Context(), approved: make(chan struct{}),
	}}
	handler := p.ReviewHandler()
	if got := check(handler, httptest.NewRequest(http.MethodGet, "/pending", nil)); got != http.StatusNotFound {
		t.Fatalf("expired payload remained visible: %d", got)
	}
	if got := approve(t, handler, review); got != http.StatusConflict {
		t.Fatalf("expired approval was accepted without a context signal: %d", got)
	}
}
