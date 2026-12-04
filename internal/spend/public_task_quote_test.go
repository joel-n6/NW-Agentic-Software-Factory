package spend

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPublicTaskQuotePreviewBindsWorkerAndCallbackWithoutReserving(t *testing.T) {
	root, pool := testPool(t, 1_000_000)
	g, key := testGrant(pool, 1, 1)
	g.Model = contracts.CodexSmokeModel
	input := contracts.PublicTaskInput{
		Task: contracts.PublicFileTask{
			SchemaVersion: contracts.Version, File: "interval.py",
			Instructions:   "Return the number of complete minutes in a nonnegative interval.",
			PreimageSHA256: contracts.SHA256([]byte("print(17)\n")),
			CheckSHA256:    contracts.SHA256([]byte("independent fixture")),
		},
		Preimage: "print(17)\n",
	}
	svc, launch, enrollment := startAuthorizedPublicTask(t, g, input)
	enrollPublicTaskQuote(t, &enrollment, input)
	enrollment.Quote.ExpiresAt = enrollment.Terms.ExpiresAt.Add(time.Minute)
	sealQuoteTerms(t, &enrollment)

	makeHandler := func(e PendingEnrollment) *PendingAuthorizer {
		t.Helper()
		h, err := NewPendingAuthorizer(t.Context(), root, e, launch.ProfileSHA256, ReviewWindow)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := makeHandler(enrollment)
	const unrelated = "unrelated generated developer context"
	exact := publicTaskEnvelope(t, g.Model, input.Prompt())
	exact = strings.Replace(exact, `"client_metadata":{}`, `"client_metadata":{"fixture":"`+unrelated+`"}`, 1)
	if !strings.Contains(exact, unrelated) {
		t.Fatal("preview test did not include unrelated input")
	}
	expired := enrollment
	expired.Terms.ExpiresAt = expired.Terms.NotBefore.Add(time.Millisecond)
	if status := check(makeHandler(expired), request(t.Context(), key, exact)); status != http.StatusForbidden {
		t.Fatalf("expired grant with a current quote got %d", status)
	}
	foreign := enrollment
	foreignTask := *enrollment.PublicTask
	foreignTask.Binding.TaskSHA256 = contracts.SHA256([]byte("unrelated task"))
	foreign.PublicTask = &foreignTask
	if status := check(makeHandler(foreign), request(t.Context(), key, exact)); status != http.StatusConflict {
		t.Fatalf("foreign enrolled task got %d", status)
	}
	foreign.Worker.RequestSHA256 = contracts.SHA256([]byte("other worker request"))
	foreign.PublicTask = enrollment.PublicTask
	if status := check(makeHandler(foreign), request(t.Context(), key, exact)); status != http.StatusConflict {
		t.Fatalf("foreign worker got %d", status)
	}
	for name, body := range map[string]string{
		"preimage": strings.Replace(exact, "print(17)", "print(52)", 1),
		"model":    publicTaskEnvelope(t, contracts.PublicTaskLunaModel, input.Prompt()),
		"clamp":    publicTaskEnvelope(t, g.Model, contracts.ReviewedClampPrompt),
	} {
		if body == exact {
			t.Fatalf("test did not change %s", name)
		}
		if status := check(h, request(t.Context(), key, body)); status != http.StatusForbidden {
			t.Fatalf("changed %s got %d", name, status)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	callback := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() {
		h.ServeHTTP(callback, request(ctx, key, exact))
		close(finished)
	}()
	review := h.ReviewHandler()
	pending, raw := currentPending(t, review)
	if pending.Launch != launch.Ref || raw != nil || pending.RequestBytes != len(exact) ||
		pending.RequestSHA256 != contracts.SHA256([]byte(exact)) {
		t.Fatalf("unrelated callback readback: %+v", pending)
	}
	readback := httptest.NewRecorder()
	review.ServeHTTP(readback, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/pending", nil))
	var result struct {
		Request PendingRequest  `json:"request"`
		Quote   *QuotePreview   `json:"quote_preview"`
		Body    json.RawMessage `json:"body_base64"`
	}
	if err := json.Unmarshal(readback.Body.Bytes(), &result); err != nil || result.Quote == nil {
		t.Fatalf("quote preview missing: %d, %v", readback.Code, err)
	}
	if result.Request != pending || result.Body != nil || strings.Contains(readback.Body.String(), unrelated) {
		t.Fatal("quote preview leaked callback content or changed its fingerprint")
	}
	q := enrollment.Quote
	want := QuotePreview{
		ProjectionSHA256: q.ProjectedRequestSHA256, QuoteSHA256: enrollment.Terms.PricingBasisSHA256,
		PricingEvidenceSHA256: q.PricingEvidenceSHA256, Model: q.Model,
		AssumedMaxInputTokens: q.MaxInputTokens, ProjectedMaxOutputTokens: q.MaxOutputTokens,
		WorstCaseMicroUSD: 870, ExpiresAt: q.ExpiresAt,
	}
	if *result.Quote != want {
		t.Fatalf("unexpected quote: %+v", *result.Quote)
	}
	if status := approve(t, review, pending); status != http.StatusForbidden {
		t.Fatalf("preview accepted approval with status %d", status)
	}
	assertQuoteReadRejectsSupersededCallback(t, h)

	for _, path := range []string{enrollment.ReviewedFiles.TLSPeerPolicy, enrollment.ReviewedFiles.Route} {
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		resealQuoteFixture(t, path, []byte("different fixture"))
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/pending", nil)
		if status := check(review, r); status != http.StatusNotFound {
			t.Fatalf("stale reviewed file %q still exposes a quote: %d", path, status)
		}
		if status := check(h, request(t.Context(), key, exact)); status != http.StatusForbidden {
			t.Fatalf("callback from changed file %q got %d", path, status)
		}
		resealQuoteFixture(t, path, original)
	}
	if _, err := svc.Stop(t.Context(), launch.Ref); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/pending", nil)
	if status := check(review, r); status != http.StatusNotFound {
		t.Fatalf("canceled worker still exposes a quote: %d", status)
	}
	cancel()
	<-finished
	if callback.Code != http.StatusForbidden || callback.Header().Get("X-Factory-Dispatch-Id") != "" {
		t.Fatalf("preview returned a permit: %d", callback.Code)
	}
	if state := readLedger(t, root); len(state.Pending) != 0 || len(state.Reservations) != 0 {
		t.Fatal("quote preview changed the ledger")
	}
	if _, err := ReservedDispatch(t.Context(), root, enrollment); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("preview identifies a paid dispatch: %v", err)
	}
}

func TestVerifyReviewedRouteRefusesChangedSeals(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	route, tls := filepath.Join(dir, "route"), filepath.Join(dir, "tls")
	if err := os.WriteFile(route, []byte("route"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tls, []byte("tls"), 0o400); err != nil {
		t.Fatal(err)
	}
	e := PendingEnrollment{Quote: &ReviewedQuote{
		HostRouteSHA256: contracts.SHA256([]byte("route")), TLSPeerPolicySHA256: contracts.SHA256([]byte("tls")),
	}, ReviewedFiles: &ReviewedRouteFiles{Route: route, TLSPeerPolicy: tls}}
	if err := e.VerifyReviewedRoute(); err != nil {
		t.Fatal(err)
	}
	resealQuoteFixture(t, tls, []byte("changed policy"))
	if err := e.VerifyReviewedRoute(); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatal("retained the quote after its TLS policy changed")
	}
	if err := os.Remove(route); err != nil {
		t.Fatal(err)
	}
	if err := e.VerifyReviewedRoute(); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatal("treated mismatched policy as unavailable when another seal was missing")
	}
	resealQuoteFixture(t, tls, []byte("tls"))
	if err := e.VerifyReviewedRoute(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("did not identify a missing route seal")
	}
	resealQuoteFixture(t, route, []byte("route"))
	if os.Geteuid() != 0 {
		if err := os.Chmod(route, 0); err != nil {
			t.Fatal(err)
		}
		if err := e.VerifyReviewedRoute(); !PricingEvidenceUnavailable(err) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("unreadable seal was treated as an observed mismatch: %v", err)
		}
	}
}

func TestSealedPricingFileDistinguishesMissingFromChanged(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seal := filepath.Join(dir, "seal")
	missing := filepath.Join(dir, "missing")
	link := filepath.Join(dir, "dangling")
	raw := []byte("route")
	if err := os.WriteFile(seal, raw, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(missing, link); err != nil {
		t.Fatal(err)
	}
	socketDir, err := os.MkdirTemp("", "seal-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(socketDir) })
	socketRoot, err := filepath.EvalSymlinks(socketDir)
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(socketRoot, "sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	pin := contracts.SHA256(raw)
	if _, err := LoadPinnedPendingEnrollmentMetadata(socket, pin); err == nil || PricingEvidenceUnavailable(err) {
		t.Fatalf("a present nonregular enrollment was reported as unreadable: %v", err)
	}
	for _, tc := range []struct {
		name, path, digest string
		want, unavailable  bool
	}{
		{"exact file", seal, pin, true, false},
		{"wrong pin", seal, contracts.SHA256([]byte("different")), false, false},
		{"directory", dir, pin, false, false},
		{"socket", socket, pin, false, false},
		{"missing", missing, pin, false, true},
		{"missing parent", filepath.Join(missing, "seal"), pin, false, true},
		{"dangling link", link, pin, false, false},
		{"dangling parent link", filepath.Join(link, "seal"), pin, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifySealedFile(tc.path, tc.digest)
			if (err == nil) != tc.want || PricingEvidenceUnavailable(err) != tc.unavailable {
				t.Fatalf("unexpected seal result: %v", err)
			}
		})
	}
}

// Deadline pauses the GET after it captures the pending pointer and before it
// enters the worker/file verification. The original callback remains healthy
// so only the final snapshot can reject the replaced pointer.
type pausedQuoteRead struct {
	context.Context
	started chan struct{}
	resume  <-chan struct{}
	mark    sync.Once
}

func (r *pausedQuoteRead) Deadline() (time.Time, bool) {
	r.mark.Do(func() { close(r.started) })
	<-r.resume
	return r.Context.Deadline()
}

func assertQuoteReadRejectsSupersededCallback(t *testing.T, h *PendingAuthorizer) {
	t.Helper()
	resumeCtx, resume := context.WithCancel(t.Context())
	defer resume()
	wait := &pausedQuoteRead{Context: t.Context(), started: make(chan struct{}), resume: resumeCtx.Done()}
	read := httptest.NewRequestWithContext(wait, http.MethodGet, "/pending", nil)
	status := make(chan int, 1)
	go func() {
		status <- check(h.ReviewHandler(), read)
	}()
	select {
	case <-wait.started:
	case got := <-status:
		t.Fatalf("quote read did not enter freshness check: %d", got)
	case <-time.After(time.Second):
		t.Fatal("quote read never entered freshness check")
	}
	h.mu.Lock()
	original := h.current
	if !original.awaiting() {
		h.mu.Unlock()
		t.Fatal("fixture lost the original callback before replacing it")
	}
	replacement := *original
	replacement.request.CallbackID = contracts.SHA256([]byte("replacement callback"))
	h.current = &replacement
	h.mu.Unlock()
	resume()
	if got := <-status; got != http.StatusNotFound {
		t.Fatalf("quote read for superseded callback returned %d", got)
	}
	h.mu.Lock()
	if h.current == &replacement {
		h.current = original
	}
	h.mu.Unlock()
}

func TestPublicTaskQuoteRequiresPreviewAndLeavesLegacyClampSelection(t *testing.T) {
	_, pool := testPool(t, 1000)
	g, _ := testGrant(pool, 1, 1)
	g.Model = contracts.CodexSmokeModel
	_, _, enrollment := pendingWorker(t, g, pendingRunner{})
	input := contracts.PublicTaskInput{
		Task: contracts.PublicFileTask{
			SchemaVersion: contracts.Version, File: "interval.py", Instructions: "Fix the public interval fixture.",
			PreimageSHA256: contracts.SHA256([]byte("print(17)\n")),
			CheckSHA256:    contracts.SHA256([]byte("independent fixture")),
		},
		Preimage: "print(17)\n",
	}
	enrollPublicTaskQuote(t, &enrollment, input)
	if err := enrollment.validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*PendingEnrollment){
		"dispatch selection": func(e *PendingEnrollment) { e.PreviewOnly = false },
		"missing quote":      func(e *PendingEnrollment) { e.Quote, e.ReviewedFiles = nil, nil },
		"missing files":      func(e *PendingEnrollment) { e.ReviewedFiles = nil },
		"quote ends before the grant": func(e *PendingEnrollment) {
			e.Quote.ExpiresAt = e.Terms.ExpiresAt.Add(-time.Second)
			sealQuoteTerms(t, e)
		},
		"unsealed later quote": func(e *PendingEnrollment) {
			e.Quote.ExpiresAt = e.Terms.ExpiresAt.Add(time.Minute)
		},
		"foreign projection": func(e *PendingEnrollment) {
			e.Quote.ProjectedRequestSHA256 = contracts.SHA256([]byte("different deployed envelope"))
			sealQuoteTerms(t, e)
		},
		"foreign quote model": func(e *PendingEnrollment) {
			e.Quote.Model = contracts.PublicTaskLunaModel
		},
	} {
		t.Run(name, func(t *testing.T) {
			changed, q := enrollment, *enrollment.Quote
			changed.Quote = &q
			change(&changed)
			if changed.validate() == nil {
				t.Fatal("incompatible quote mode or binding accepted")
			}
		})
	}

	clamp := enrollment
	quote := *clamp.Quote
	clamp.PreviewOnly, clamp.PublicTask, clamp.Quote = false, nil, &quote
	legacyBody := publicTaskEnvelope(t, g.Model, contracts.ReviewedClampPrompt)
	projected, err := projectedRequestDigest([]byte(legacyBody))
	if err != nil {
		t.Fatal(err)
	}
	clamp.Quote.ProjectedRequestSHA256 = projected
	sealQuoteTerms(t, &clamp)
	if err := clamp.validate(); err != nil || !clamp.matchesProjection([]byte(legacyBody)) || clamp.quotePreview() != nil {
		t.Fatalf("existing reviewed clamp quote changed behavior: %v", err)
	}
	if clamp.matchesProjection([]byte(publicTaskEnvelope(t, g.Model, input.Prompt()))) {
		t.Fatal("legacy clamp quote accepted another task")
	}
}

func enrollPublicTaskQuote(t *testing.T, e *PendingEnrollment, input contracts.PublicTaskInput) {
	t.Helper()
	projection, err := ReviewPublicTask(input)
	if err != nil {
		t.Fatal(err)
	}
	e.PreviewOnly, e.PublicTask = true, &projection
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.ReviewedFiles = &ReviewedRouteFiles{Route: filepath.Join(dir, "route.yaml"), TLSPeerPolicy: filepath.Join(dir, "tls.pem")}
	routeBytes, tlsBytes := []byte("sealed synthetic transform"), []byte("synthetic CA")
	for path, data := range map[string][]byte{e.ReviewedFiles.Route: routeBytes, e.ReviewedFiles.TLSPeerPolicy: tlsBytes} {
		if err := os.WriteFile(path, data, 0o400); err != nil {
			t.Fatal(err)
		}
	}
	e.HostRouteSHA256 = contracts.SHA256(routeBytes)
	e.Quote = &ReviewedQuote{
		SchemaVersion: version, HostRouteSHA256: e.HostRouteSHA256,
		TLSPeerPolicySHA256: contracts.SHA256(tlsBytes), ProjectedRequestSHA256: projection.RequestSHA256,
		PricingEvidenceSHA256: contracts.SHA256([]byte("synthetic tariff evidence")),
		Model:                 contracts.CodexSmokeModel,
		MaxInputTokens:        101, MaxOutputTokens: contracts.ReviewedOutputTokenLimit, Dispatches: 1,
		InputMicroUSDPerMillion: 400_000, CacheWriteMicroUSDPerMillion: 500_000, OutputMicroUSDPerMillion: 1_600_000,
		ExpiresAt: e.Terms.ExpiresAt,
	}
	sealQuoteTerms(t, e)
}

func sealQuoteTerms(t *testing.T, e *PendingEnrollment) {
	t.Helper()
	amount, err := e.Quote.worstCase()
	if err != nil {
		t.Fatal(err)
	}
	sha, err := contracts.Digest(*e.Quote)
	if err != nil {
		t.Fatal(err)
	}
	e.Terms.PricingBasisSHA256, e.Terms.WorstCaseMicroUSD = sha, amount
}

func resealQuoteFixture(t *testing.T, path string, bytes []byte) {
	t.Helper()
	staged := path + ".replacement"
	if err := os.WriteFile(staged, bytes, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staged, path); err != nil {
		t.Fatal(err)
	}
}
