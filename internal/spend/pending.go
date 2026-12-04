package spend

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

// ReviewWindow leaves time for gateway response delivery inside Agentgateway's
// measured two-second callback timeout. It bounds review and reservation together.
const ReviewWindow = 1200 * time.Millisecond

// PendingEnrollment is the trusted launch and budget configuration. Request
// fingerprint fields in Terms are unset until the owner reviews one callback.
type PendingEnrollment struct {
	HostRouteSHA256  string                 `json:"host_route_sha256"`
	Worker           worker.DispatchBinding `json:"worker"`
	Terms            Grant                  `json:"terms"`
	Quote            *ReviewedQuote         `json:"reviewed_quote,omitempty"`
	ReviewedFiles    *ReviewedRouteFiles    `json:"reviewed_files,omitempty"`
	PublicTask       *PublicTaskProjection  `json:"public_task_projection,omitempty"`
	PreviewOnly      bool                   `json:"preview_only,omitempty"`
	FundedPublicTask *FundedPublicTask      `json:"funded_public_task,omitempty"`
}

func LoadPendingEnrollment(path string) (PendingEnrollment, error) {
	var enrollment PendingEnrollment
	if err := loadPrivate(path, &enrollment); err != nil {
		return PendingEnrollment{}, err
	}
	return enrollment, enrollment.validate()
}

// LoadPinnedPendingEnrollmentMetadata validates the exact private enrollment metadata.
// Its preview caller binds the request before independently checking the seals.
func LoadPinnedPendingEnrollmentMetadata(path, sha256 string) (PendingEnrollment, error) {
	var enrollment PendingEnrollment
	if !contracts.IsDigest(sha256) {
		return enrollment, contracts.Reject(contracts.CodeInvalid, "spend enrollment requires a reviewed SHA-256 digest")
	}
	if err := loadPrivatePinned(path, sha256, &enrollment); err != nil {
		return enrollment, err
	}
	return enrollment, enrollment.validateMetadata()
}

// VerifyReviewedRoute checks that a reviewed quote still has its sealed
// local route and TLS inputs after other preview reads.
func (e PendingEnrollment) VerifyReviewedRoute() error {
	if e.Quote == nil {
		return nil
	}
	if e.ReviewedFiles == nil {
		return contracts.Reject(contracts.CodeConflict, "reviewed quote requires sealed route and TLS inputs")
	}
	if err := e.ReviewedFiles.verify(*e.Quote); err != nil {
		return contracts.WithCause(contracts.CodeConflict, "reviewed route or TLS inputs are unavailable or changed; refresh the spend preview", err)
	}
	return nil
}

func (e PendingEnrollment) validate() error {
	if err := e.validateMetadata(); err != nil {
		return err
	}
	return e.VerifyReviewedRoute()
}

func (e PendingEnrollment) validateMetadata() error {
	if !contracts.IsDigest(e.HostRouteSHA256) || e.Terms.RequestBytes != 0 || e.Terms.RequestSHA256 != "" {
		return errors.New("pending review requires an exact host route and unset request fingerprint")
	}
	if err := e.Worker.Validate(); err != nil {
		return err
	}
	if e.FundedPublicTask != nil && (e.PublicTask != nil || e.PreviewOnly) {
		return errors.New("funded public task cannot select preview or synthetic authority")
	}
	if e.FundedPublicTask == nil && e.Quote != nil && e.PreviewOnly != (e.PublicTask != nil) {
		return errors.New("select preview for a reviewed public task quote or dispatch for a reviewed clamp quote")
	}
	if (e.Quote == nil) != (e.ReviewedFiles == nil) {
		return errors.New("reviewed quote requires sealed route and TLS policy files")
	}
	if task := e.PublicTask; task != nil && ((e.PreviewOnly && e.Quote == nil) || task.Binding.FundedPublicTask ||
		!contracts.ValidPublicTaskModel(task.Binding.Model) || e.Terms.Model != task.Binding.EffectiveModel() ||
		!contracts.IsDigest(task.Binding.TaskSHA256) || !contracts.IsDigest(task.Binding.PromptSHA256) ||
		!contracts.IsDigest(task.RequestSHA256)) {
		return errors.New("public task requires an exact enrolled task and prompt projection")
	}
	model := contracts.CodexSmokeModel
	if e.FundedPublicTask != nil {
		if err := e.FundedPublicTask.matches(e.Quote, e.Terms); err != nil {
			return err
		}
		model = contracts.PublicTaskLunaModel
	}
	if q := e.Quote; q != nil {
		if task := e.PublicTask; task != nil {
			if err := q.matchesPublicTask(*task); err != nil {
				return err
			}
		}
		amount, err := q.worstCaseFor(model)
		digest, hashErr := contracts.Digest(*q)
		if err != nil || hashErr != nil || q.HostRouteSHA256 != e.HostRouteSHA256 || q.Model != e.Terms.Model ||
			q.ExpiresAt.Before(e.Terms.ExpiresAt) || digest != e.Terms.PricingBasisSHA256 || amount != e.Terms.WorstCaseMicroUSD {
			return errors.New("pending terms do not match the measured route and reviewed quote")
		}
	}
	return e.Terms.validateTerms()
}

// PendingRequest identifies one bounded HTTP callback on the reviewed host
// route. Every field must match the currently pending request for approval.
type PendingRequest struct {
	CallbackID      string              `json:"callback_id"`
	HostRouteSHA256 string              `json:"host_route_sha256"`
	Launch          contracts.LaunchRef `json:"launch"`
	RequestSHA256   string              `json:"request_sha256"`
	RequestBytes    int                 `json:"request_bytes"`
	ExpiresAt       time.Time           `json:"expires_at"`
}

// QuotePreview records the local quote assumptions for a matched callback.
type QuotePreview struct {
	ProjectionSHA256         string    `json:"projection_sha256"`
	QuoteSHA256              string    `json:"quote_sha256"`
	PricingEvidenceSHA256    string    `json:"pricing_evidence_sha256"`
	Model                    string    `json:"model"`
	AssumedMaxInputTokens    int64     `json:"assumed_max_input_tokens"`
	ProjectedMaxOutputTokens int64     `json:"projected_max_output_tokens"`
	WorstCaseMicroUSD        int64     `json:"worst_case_micro_usd"`
	ExpiresAt                time.Time `json:"expires_at"`
}

func (e PendingEnrollment) quotePreview() *QuotePreview {
	q := e.Quote
	if !e.PreviewOnly || e.PublicTask == nil || q == nil {
		return nil
	}
	return &QuotePreview{
		ProjectionSHA256: q.ProjectedRequestSHA256, QuoteSHA256: e.Terms.PricingBasisSHA256,
		PricingEvidenceSHA256: q.PricingEvidenceSHA256, Model: q.Model,
		AssumedMaxInputTokens: q.MaxInputTokens, ProjectedMaxOutputTokens: q.MaxOutputTokens,
		WorstCaseMicroUSD: e.Terms.WorstCaseMicroUSD, ExpiresAt: q.ExpiresAt,
	}
}

type pendingFence struct {
	// Older fences still consume capacity and have no dispatch attribution.
	CallbackID           string    `json:"callback_id,omitempty"`
	EnrollmentSHA256     string    `json:"enrollment_sha256,omitempty"`
	ChildDirectorySHA256 string    `json:"child_directory_sha256,omitempty"`
	LaunchSHA256         string    `json:"launch_sha256"`
	CredentialSHA256     string    `json:"credential_sha256"`
	ReviewSHA256         string    `json:"review_sha256"`
	ExpiresAt            time.Time `json:"expires_at"`
}

func (f pendingFence) valid() bool {
	return ((f.CallbackID == "" && f.EnrollmentSHA256 == "") ||
		(contracts.IsDigest(f.CallbackID) && contracts.IsDigest(f.EnrollmentSHA256))) &&
		(f.ChildDirectorySHA256 == "" || contracts.IsDigest(f.ChildDirectorySHA256)) &&
		contracts.IsDigest(f.LaunchSHA256) && contracts.IsDigest(f.CredentialSHA256) &&
		contracts.IsDigest(f.ReviewSHA256) && !f.ExpiresAt.IsZero() && f.ExpiresAt.Location() == time.UTC
}

func (f pendingFence) record(ctx context.Context, path string, pool Pool) error {
	return withLedger(ctx, path, pool, func(root *os.Root, current ledger, _ int64) error {
		if !f.matchesDirectory(root) {
			return ErrUnavailable
		}
		for _, old := range current.Reservations {
			if old.LaunchSHA256 == f.LaunchSHA256 || old.CredentialSHA256 == f.CredentialSHA256 {
				return ErrConsumed
			}
		}
		for _, old := range current.Pending {
			if old.LaunchSHA256 == f.LaunchSHA256 || old.CredentialSHA256 == f.CredentialSHA256 {
				return ErrConsumed
			}
		}
		if len(current.Pending) == maxPending {
			return ErrExhausted
		}
		current.Pending = append(current.Pending, f)
		if err := publish(root, current, false); err != nil {
			return ErrUnavailable
		}
		return nil
	})
}

func (f pendingFence) matchesDirectory(root *os.Root) bool {
	if f.ChildDirectorySHA256 == "" {
		return true
	}
	digest, err := fundingDirectory(root)
	return err == nil && digest == f.ChildDirectorySHA256
}

// ReservedDispatch reads the callback identity only when the exact enrollment
// has both an admission fence and a durable reservation. It never releases funds.
func ReservedDispatch(ctx context.Context, path string, enrollment PendingEnrollment) (string, error) {
	if err := enrollment.validate(); err != nil {
		return "", err
	}
	terms := enrollment.Terms
	launch, err := contracts.Digest(terms.Launch)
	if err != nil {
		return "", err
	}
	pin, err := contracts.Digest(enrollment)
	if err != nil {
		return "", err
	}
	var dispatch string
	ctx, cancel := context.WithTimeout(ctx, reservationTimeout)
	defer cancel()
	err = withLedger(ctx, path, terms.Pool, func(root *os.Root, current ledger, _ int64) error {
		reserved := slices.ContainsFunc(current.Reservations, func(r reservation) bool {
			return r.LaunchSHA256 == launch && r.CredentialSHA256 == terms.CredentialSHA256 && r.AmountMicroUSD == terms.WorstCaseMicroUSD
		})
		if reserved {
			for _, f := range current.Pending {
				if f.EnrollmentSHA256 == pin && f.LaunchSHA256 == launch && f.CredentialSHA256 == terms.CredentialSHA256 &&
					f.matchesDirectory(root) {
					dispatch = f.CallbackID
					return nil
				}
			}
		}
		return ErrUnavailable
	})
	return dispatch, err
}

type pendingReview struct {
	request  PendingRequest
	body     []byte
	ctx      context.Context
	approved chan struct{}
	decided  bool
}

// awaiting is evaluated under the authorizer mutex.
func (r *pendingReview) awaiting() bool {
	return r != nil && !r.decided && r.ctx.Err() == nil && time.Now().Before(r.request.ExpiresAt)
}

// PendingAuthorizer exposes the TCP callback and a separate owner review
// handler. The review handler must only be mounted on a private local socket.
type PendingAuthorizer struct {
	path          string
	enrollment    PendingEnrollment
	profileSHA256 string
	window        time.Duration
	funding       *FundingAuthority
	mu            sync.Mutex
	current       *pendingReview
}

func NewPendingAuthorizer(ctx context.Context, path string, enrollment PendingEnrollment, profileSHA256 string, window time.Duration) (*PendingAuthorizer, error) {
	if enrollment.FundedPublicTask != nil {
		return nil, errors.New("funded public task requires its verified parent allocation")
	}
	return newPendingAuthorizer(ctx, path, enrollment, profileSHA256, window, nil)
}

// NewFundedPendingAuthorizer requires an independently verifiable parent
// allocation and the authorized worker-profile digest selected by the host.
func NewFundedPendingAuthorizer(ctx context.Context, path string, enrollment PendingEnrollment, profileSHA256 string, window time.Duration, funding FundingAuthority) (*PendingAuthorizer, error) {
	receipt, err := VerifyTaskFunding(ctx, funding.State, funding.Pool, path, enrollment,
		funding.Receipt.ReleaseSHA256, funding.Receipt.EnrollmentSHA256)
	if err != nil {
		return nil, err
	}
	if receipt != funding.Receipt {
		return nil, errors.New("funded authorizer receipt differs from the exact parent allocation")
	}
	return newPendingAuthorizer(ctx, path, enrollment, profileSHA256, window, &funding)
}

func newPendingAuthorizer(ctx context.Context, path string, enrollment PendingEnrollment, profileSHA256 string, window time.Duration, funding *FundingAuthority) (*PendingAuthorizer, error) {
	if err := enrollment.validate(); err != nil {
		return nil, err
	}
	if window <= 0 || window > ReviewWindow {
		return nil, errors.New("pending approval window is outside the supported bound")
	}
	if !contracts.IsDigest(profileSHA256) {
		return nil, errors.New("pending dispatch requires the approved gateway profile pin")
	}
	if id, err := worker.JournalID(enrollment.Worker.StateRoot); err != nil || id != enrollment.Worker.JournalSHA256 {
		return nil, errors.New("cannot verify the approved worker journal for pending dispatch")
	}
	ctx, stop := context.WithTimeout(ctx, reservationTimeout)
	defer stop()
	if err := enrollment.checkPool(ctx, path); err != nil {
		return nil, err
	}
	return &PendingAuthorizer{path: path, enrollment: enrollment, profileSHA256: profileSHA256, window: window, funding: funding}, nil
}

func (a *PendingAuthorizer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	grant := a.enrollment.Terms
	now := time.Now()
	if !validCallback(r, grant.CredentialSHA256) || r.ContentLength > maxRequest ||
		now.Before(grant.NotBefore) || !now.Before(grant.ExpiresAt) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	deadline := now.Add(a.window)
	if grant.ExpiresAt.Before(deadline) {
		deadline = grant.ExpiresAt
	}
	ctx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequest+1))
	if err != nil || len(body) == 0 || len(body) > maxRequest ||
		(r.ContentLength >= 0 && r.ContentLength != int64(len(body))) ||
		!jsontext.Value(body).IsValid() || !matchesModel(body, grant.Model) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !a.enrollment.matchesProjection(body) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	grant.RequestSHA256, grant.RequestBytes = contracts.SHA256(body), len(body)
	if err := grant.validate(); err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var id [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	request := PendingRequest{
		CallbackID: hex.EncodeToString(id[:]), HostRouteSHA256: a.enrollment.HostRouteSHA256,
		Launch: grant.Launch, RequestSHA256: grant.RequestSHA256, RequestBytes: grant.RequestBytes,
		ExpiresAt: deadline.UTC(),
	}
	if a.enrollment.PreviewOnly {
		if err := a.withWorker(ctx, func() error {
			if !a.enrollment.quoteCurrent() {
				return ErrUnavailable
			}
			return nil
		}); err != nil {
			writeDecision(w, ctx, err, "")
			return
		}
		a.mu.Lock()
		if a.current != nil {
			a.mu.Unlock()
			w.WriteHeader(http.StatusConflict)
			return
		}
		if a.enrollment.Quote != nil {
			body = nil
		}
		a.current = &pendingReview{request: request, body: body, ctx: ctx}
		a.mu.Unlock()
		<-ctx.Done()
		a.mu.Lock()
		a.current = nil
		a.mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
		return
	}
	// These typed records contain no maps or custom encoders other than time.
	launchDigest, launchErr := contracts.Digest(grant.Launch)
	reviewDigest, reviewErr := contracts.Digest(request)
	enrollmentDigest, enrollmentErr := contracts.Digest(a.enrollment)
	if launchErr != nil || reviewErr != nil || enrollmentErr != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	fence := pendingFence{
		LaunchSHA256: launchDigest, CredentialSHA256: grant.CredentialSHA256,
		ReviewSHA256: reviewDigest, ExpiresAt: request.ExpiresAt,
		CallbackID: request.CallbackID, EnrollmentSHA256: enrollmentDigest,
	}
	if a.funding != nil {
		fence.ChildDirectorySHA256 = a.funding.Receipt.ChildDirectorySHA256
	}
	if err := a.withWorker(ctx, func() error { return fence.record(ctx, a.path, grant.Pool) }); err != nil {
		writeDecision(w, ctx, err, "")
		return
	}
	review := &pendingReview{request: request, body: body, ctx: ctx, approved: make(chan struct{})}
	a.mu.Lock()
	a.current = review
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.current = nil
		a.mu.Unlock()
	}()

	select {
	case <-ctx.Done():
		w.WriteHeader(http.StatusForbidden)
		return
	case <-review.approved:
	}
	if ctx.Err() != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	grantDigest, err := contracts.Digest(struct {
		Grant  Grant
		Review PendingRequest
	}{Grant: grant, Review: request})
	if err == nil {
		err = a.withWorker(ctx, func() error {
			if !a.enrollment.quoteCurrent() {
				return ErrUnavailable
			}
			if a.funding != nil {
				if err := a.funding.claim(ctx, a.path, a.enrollment, request.CallbackID); err != nil {
					return err
				}
			}
			return grant.reserve(ctx, a.path, time.Now, launchDigest, grantDigest, &fence)
		})
	}
	writeDecision(w, ctx, err, request.CallbackID)
}

func (e PendingEnrollment) matchesProjection(body []byte) bool {
	if task := e.taskProjection(); task != nil {
		projected, err := projectedRequestDigestFor(body, e.Terms.Model, task.Binding.PromptSHA256, true)
		return err == nil && projected == task.RequestSHA256 && e.quoteCurrent()
	}
	if !e.PreviewOnly && e.Quote == nil {
		return true
	}
	projected, err := projectedRequestDigest(body)
	return err == nil && (e.Quote == nil || projected == e.Quote.ProjectedRequestSHA256) && e.quoteCurrent()
}

func (e PendingEnrollment) quoteCurrent() bool {
	q := e.Quote
	return q == nil || (time.Now().Before(q.ExpiresAt) && e.ReviewedFiles.matches(*q))
}

func (a *PendingAuthorizer) withWorker(ctx context.Context, admit func() error) error {
	terms := a.enrollment.Terms
	var task *contracts.PublicTaskBinding
	if projection := a.enrollment.taskProjection(); projection != nil {
		task = &projection.Binding
	}
	err := a.enrollment.Worker.WithProjectedDispatch(ctx, terms.Launch, a.profileSHA256, terms.ExpiresAt, task, admit)
	var failure *contracts.Error
	if errors.As(err, &failure) && failure.Code == contracts.CodeConflict {
		return ErrConsumed
	}
	if err != nil && !errors.Is(err, ErrConsumed) && !errors.Is(err, ErrExhausted) {
		return ErrUnavailable
	}
	return err
}

func (e PendingEnrollment) taskProjection() *PublicTaskProjection {
	if e.FundedPublicTask != nil {
		return &e.FundedPublicTask.Projection
	}
	return e.PublicTask
}

// quoteRequest snapshots the exact pending callback after file verification
// while the worker step is still locked against cancellation.
func (a *PendingAuthorizer) quoteRequest(ctx context.Context, observed *pendingReview) (PendingRequest, bool) {
	ctx, cancel := context.WithDeadline(ctx, observed.request.ExpiresAt)
	defer cancel()
	stop := context.AfterFunc(observed.ctx, cancel)
	defer stop()
	var snapshot PendingRequest
	err := a.withWorker(ctx, func() error {
		if !a.enrollment.quoteCurrent() {
			return ErrUnavailable
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.current != observed || !observed.awaiting() || ctx.Err() != nil {
			return ErrUnavailable
		}
		snapshot = observed.request
		return nil
	})
	return snapshot, err == nil
}

// ReviewHandler requires filesystem-scoped operator authority. Legacy reviews
// expose the body while a callback waits. Quote previews expose its fingerprint.
func (a *PendingAuthorizer) ReviewHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch {
		case r.Method == http.MethodGet && r.RequestURI == "/pending":
			a.mu.Lock()
			current := a.current
			eligible := current.awaiting()
			a.mu.Unlock()
			if !eligible {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			snapshot := struct {
				Request PendingRequest `json:"request"`
				Body    []byte         `json:"body_base64,omitempty"`
				Quote   *QuotePreview  `json:"quote_preview,omitempty"`
			}{Quote: a.enrollment.quotePreview()}
			if snapshot.Quote != nil {
				request, ok := a.quoteRequest(r.Context(), current)
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				snapshot.Request = request
			} else {
				snapshot.Request, snapshot.Body = current.request, current.body
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(snapshot)
		case r.Method == http.MethodPost && r.RequestURI == "/approve":
			if a.enrollment.PreviewOnly {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			var exact PendingRequest
			body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
			if err != nil || len(body) > 4096 || !validContentHeaders(r) || jsoninput.Decode(body, &exact) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			current := a.current
			if !current.awaiting() || r.Context().Err() != nil || current.request != exact {
				w.WriteHeader(http.StatusConflict)
				return
			}
			current.decided = true
			close(current.approved)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}
