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
	"testing/synctest"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

type pendingRunner struct {
	start   func()
	offline bool
}

func (r pendingRunner) Start(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	if r.start != nil {
		r.start()
	}
	return contracts.RunnerObservation{}, errors.New("synthetic start reply lost")
}

func (pendingRunner) Observe(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return contracts.RunnerObservation{}, errors.New("synthetic observation lost")
}

func (pendingRunner) Stop(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return contracts.RunnerObservation{}, errors.New("synthetic stop reply lost")
}

func pendingWorker(t *testing.T, grant Grant, runner pendingRunner) (worker.Service, contracts.LaunchRequest, PendingEnrollment) {
	t.Helper()
	state := filepath.Join(t.TempDir(), "worker")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := worker.JournalID(state)
	if err != nil {
		t.Fatal(err)
	}
	sha := contracts.SHA256([]byte("synthetic configuration"))
	request := contracts.LaunchRequest{SchemaVersion: contracts.Version, Ref: grant.Launch, Kind: contracts.KindCodexSmoke,
		RunnerID: "fixture-runner", BootID: "fixture-boot", IssuedAt: grant.NotBefore, Deadline: grant.ExpiresAt,
		OutputLimit: 2048, ProfileSHA256: lima.NativeProfileFor(!runner.offline), PolicySHA256: sha,
		Prepared: &contracts.PreparedProfile{ManifestSHA256: sha, SubjectRevision: "fixture-base", ConfigSHA256: sha}}
	invocation, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	svc := worker.Service{Root: state, Runner: runner, Authorize: func(context.Context, contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
		return &contracts.LaunchAuthorization{SchemaVersion: contracts.Version, Allowed: true, RequestSHA256: invocation.RequestDigest,
			PolicySHA256: sha, GrantSHA256: sha, FactsSHA256: sha, DecisionSHA256: sha}, nil
	}}
	grant.RequestSHA256, grant.RequestBytes = "", 0
	return svc, request, PendingEnrollment{HostRouteSHA256: contracts.SHA256([]byte("checked route")), Terms: grant,
		Worker: worker.DispatchBinding{StateRoot: state, JournalSHA256: id, RequestSHA256: invocation.RequestDigest}}
}

func testPending(t *testing.T, path string, grant Grant, wait time.Duration) *PendingAuthorizer {
	t.Helper()
	svc, request, enrollment := pendingWorker(t, grant, pendingRunner{})
	if _, err := svc.Start(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	h, err := NewPendingAuthorizer(t.Context(), path, enrollment, lima.NativeProfileFor(true), wait)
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
	if _, err := ReservedDispatch(t.Context(), root, p.enrollment); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a pending review without a reservation returned a dispatch: %v", err)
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
	p, err := NewPendingAuthorizer(t.Context(), root, p.enrollment, lima.NativeProfileFor(true), ReviewWindow)
	if err != nil {
		t.Fatal(err)
	}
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
	got, err := ReservedDispatch(t.Context(), root, p.enrollment)
	if err != nil || got != review.CallbackID {
		t.Fatalf("durably reserved callback differs from actual permit: %q, %v", got, err)
	}
	changed := p.enrollment
	changed.HostRouteSHA256 = contracts.SHA256([]byte("different approved route"))
	if _, err := ReservedDispatch(t.Context(), root, changed); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a different enrollment disclosed the dispatch: %v", err)
	}

	// Existing stores keep their capacity holds but do not attest a callback.
	old := readLedger(t, root)
	old.Pending[0].CallbackID, old.Pending[0].EnrollmentSHA256 = "", ""
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ledgerName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReservedDispatch(t.Context(), root, p.enrollment); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("historical reservation acquired new attribution: %v", err)
	}
	if got := check(p, request(t.Context(), key, original)); got != http.StatusConflict {
		t.Fatalf("historical reservation lost its one-use fence: %d", got)
	}
	another, key := testGrant(pool, 2, 3)
	if got := check(newTestAuthorizer(t, root, another), request(t.Context(), key, syntheticBody)); got != http.StatusTooManyRequests {
		t.Fatalf("historical reservation no longer reduces the available cap: %d", got)
	}
	unchanged, err := os.ReadFile(filepath.Join(root, ledgerName))
	if err != nil || !bytes.Equal(unchanged, data) {
		t.Fatalf("reconciliation changed the historical ledger: %v", err)
	}
}

func TestUnapprovedCallbackKeepsDurableFence(t *testing.T) {
	for _, mode := range []string{"timeout", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				root, pool := testPool(t, 5)
				g, key := testGrant(pool, 1, 1)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				p := testPending(t, root, g, 250*time.Millisecond)
				result := make(chan int, 1)
				go func() { result <- check(p, request(ctx, key, syntheticBody)) }()
				// Wait for the real handler to persist the fence and enter its
				// approval wait before advancing the test clock or canceling.
				synctest.Wait()
				review, _ := currentPending(t, p.ReviewHandler())
				if mode == "canceled" {
					cancel()
				}
				if got := <-result; got != http.StatusForbidden {
					t.Fatalf("unapproved original callback returned %d", got)
				}
				if beforeDeadline := time.Now().Before(review.ExpiresAt); beforeDeadline != (mode == "canceled") {
					t.Fatalf("%s callback finished at %v with deadline %v", mode, time.Now(), review.ExpiresAt)
				}
				if got := approve(t, p.ReviewHandler(), review); got != http.StatusConflict {
					t.Fatalf("late approval returned %d", got)
				}
				if got := check(p.ReviewHandler(), httptest.NewRequest(http.MethodGet, "/pending", nil)); got != http.StatusNotFound {
					t.Fatalf("expired body was retained in review handler: %d", got)
				}
				p, err := NewPendingAuthorizer(t.Context(), root, p.enrollment, lima.NativeProfileFor(true), ReviewWindow)
				if err != nil {
					t.Fatal(err)
				}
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

func TestWorkerCancellationFencesPendingDispatchAcrossRestarts(t *testing.T) {
	for _, tc := range []struct {
		name       string
		callback   bool
		dispatched bool
	}{
		{name: "before first callback"},
		{name: "while owner review is pending", callback: true},
		{name: "after reservation can have dispatched", callback: true, dispatched: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, pool := testPool(t, 3)
			grant, key := testGrant(pool, 1, 1)
			svc, launch, enrollment := pendingWorker(t, grant, pendingRunner{})
			if _, err := svc.Start(t.Context(), launch); err != nil {
				t.Fatal(err)
			}
			p, err := NewPendingAuthorizer(t.Context(), root, enrollment, lima.NativeProfileFor(true), ReviewWindow)
			if err != nil {
				t.Fatal(err)
			}
			var review PendingRequest
			result := make(chan int, 1)
			if tc.callback {
				go func() { result <- check(p, request(t.Context(), key, syntheticBody)) }()
				review, _ = currentPending(t, p.ReviewHandler())
				if tc.dispatched {
					if approve(t, p.ReviewHandler(), review) != http.StatusNoContent || <-result != http.StatusNoContent {
						t.Fatal("synthetic dispatch did not win before cancellation")
					}
				}
			}
			cancelled, err := svc.Stop(t.Context(), launch.Ref)
			if err != nil || cancelled.CancelRequestedAt == nil || cancelled.State != contracts.LaunchCancelPending || !cancelled.LeaseOccupied {
				t.Fatalf("worker did not record cancellation while runner was unreachable: %+v %v", cancelled, err)
			}
			if tc.callback && !tc.dispatched {
				if approve(t, p.ReviewHandler(), review) != http.StatusNoContent || <-result != http.StatusConflict {
					t.Fatal("owner review after durable cancellation allowed a dispatch")
				}
			}
			restarted, err := NewPendingAuthorizer(t.Context(), root, enrollment, lima.NativeProfileFor(true), ReviewWindow)
			if err != nil || check(restarted, request(t.Context(), key, syntheticBody)) != http.StatusConflict {
				t.Fatalf("restart reopened the cancelled launch: %v", err)
			}
			got := readLedger(t, root)
			if (len(got.Pending) == 1) != tc.callback || (len(got.Reservations) == 1) != tc.dispatched ||
				(tc.dispatched && got.Reservations[0].AmountMicroUSD != grant.WorstCaseMicroUSD) {
				t.Fatalf("cancellation altered the admitted reservation or charged an unadmitted one: %+v", got)
			}
		})
	}
}

func TestPendingRequiresExactWorkerJournalAndIntent(t *testing.T) {
	root, pool := testPool(t, 1)
	grant, key := testGrant(pool, 1, 1)
	svc, launch, enrollment := pendingWorker(t, grant, pendingRunner{})
	for _, change := range []func(*worker.DispatchBinding){
		func(b *worker.DispatchBinding) { *b = worker.DispatchBinding{} },
		func(b *worker.DispatchBinding) { b.JournalSHA256 = contracts.SHA256([]byte("other journal")) },
	} {
		altered := enrollment
		change(&altered.Worker)
		if _, err := NewPendingAuthorizer(t.Context(), root, altered, lima.NativeProfileFor(true), ReviewWindow); err == nil {
			t.Fatal("pending authorizer accepted unbound or mismatched journal")
		}
	}
	p, err := NewPendingAuthorizer(t.Context(), root, enrollment, lima.NativeProfileFor(true), ReviewWindow)
	if err != nil || check(p, request(t.Context(), key, syntheticBody)) != http.StatusServiceUnavailable {
		t.Fatalf("missing worker intent allowed a callback: %v", err)
	}
	if _, err := svc.Start(t.Context(), launch); err != nil {
		t.Fatal(err)
	}
	enrollment.Worker.RequestSHA256 = contracts.SHA256([]byte("other request"))
	p, err = NewPendingAuthorizer(t.Context(), root, enrollment, lima.NativeProfileFor(true), ReviewWindow)
	if err != nil || check(p, request(t.Context(), key, syntheticBody)) != http.StatusConflict {
		t.Fatalf("wrong request digest allowed a callback: %v", err)
	}
	if got := readLedger(t, root); len(got.Pending) != 0 || len(got.Reservations) != 0 {
		t.Fatalf("unverified worker intent changed the ledger: %+v", got)
	}
}

func TestPendingRejectsExactManagedInGuestProfile(t *testing.T) {
	root, pool := testPool(t, 1)
	grant, key := testGrant(pool, 1, 1)
	svc, launch, enrollment := pendingWorker(t, grant, pendingRunner{offline: true})
	if receipt, err := svc.Start(t.Context(), launch); err != nil || !receipt.LeaseOccupied || receipt.Authorization == nil {
		t.Fatalf("the managed in-guest request must have real journal authority: %+v %v", receipt, err)
	}
	p, err := NewPendingAuthorizer(t.Context(), root, enrollment, lima.NativeProfileFor(true), ReviewWindow)
	if err != nil || check(p, request(t.Context(), key, syntheticBody)) != http.StatusConflict {
		t.Fatalf("a matching valid in-guest journal was admitted to the host gateway: %v", err)
	}
	if got := readLedger(t, root); len(got.Pending) != 0 || len(got.Reservations) != 0 {
		t.Fatalf("wrong profile altered the pending ledger: %+v", got)
	}
}

func TestWorkerStartLockBoundsPendingCallback(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		t.Run(map[bool]string{false: "start completes within window", true: "window expires during start"}[timeout], func(t *testing.T) {
			root, pool := testPool(t, 3)
			grant, key := testGrant(pool, 1, 1)
			entered, release := make(chan struct{}), make(chan struct{})
			svc, launch, enrollment := pendingWorker(t, grant, pendingRunner{start: func() { close(entered); <-release }})
			defer func() {
				// Unblock the fixture even if an assertion failed.
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			started := make(chan error, 1)
			go func() { _, err := svc.Start(t.Context(), launch); started <- err }()
			select {
			case <-entered:
			case err := <-started:
				t.Fatalf("worker did not acquire its step lock: %v", err)
			case <-time.After(time.Second):
				t.Fatal("worker did not reach synthetic start")
			}
			window := ReviewWindow
			if timeout {
				window = 60 * time.Millisecond
			}
			p, err := NewPendingAuthorizer(t.Context(), root, enrollment, lima.NativeProfileFor(true), window)
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan int, 1)
			go func() { result <- check(p, request(t.Context(), key, syntheticBody)) }()
			if timeout {
				if got := <-result; got != http.StatusServiceUnavailable {
					t.Fatalf("callback outlasted its worker lock window: %d", got)
				}
				if got := readLedger(t, root); len(got.Pending) != 0 || len(got.Reservations) != 0 {
					t.Fatalf("expired lock wait mutated the ledger: %+v", got)
				}
			} else {
				select {
				case got := <-result:
					t.Fatalf("callback returned before Start released its worker lock: %d", got)
				case <-time.After(40 * time.Millisecond):
				}
			}
			close(release)
			if err := <-started; err != nil {
				t.Fatal(err)
			}
			if !timeout {
				review, _ := currentPending(t, p.ReviewHandler())
				if approve(t, p.ReviewHandler(), review) != http.StatusNoContent || <-result != http.StatusNoContent {
					t.Fatal("worker start and pending approval deadlocked or lost authority")
				}
			}
		})
	}
}
