package dashboard

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/broker"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/subscription"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

type providerView struct {
	Budget       *contracts.BudgetReport `json:"budget_status,omitempty"`
	BudgetActive bool                    `json:"budget_active"`

	Configured       bool                             `json:"configured"`
	ConnectOpenAI    bool                             `json:"connect_openai"`
	Settings         providerconfig.Snapshot          `json:"settings"`
	Routes           []providerconfig.Route           `json:"routes"`
	ReleaseCalendars []providerconfig.ReleaseCalendar `json:"release_calendars,omitempty"`
	ReleaseProposals []releaseProposalReadback        `json:"release_proposals,omitempty"`
}

type releaseProposalReadback struct {
	Scope             contracts.Scope                    `json:"scope"`
	State             string                             `json:"state"`
	Proposal          *providerconfig.ScheduledProposal  `json:"proposal,omitempty"`
	LocalReview       *providerconfig.LocalReviewSummary `json:"local_review,omitempty"`
	LocalReviewState  string                             `json:"local_review_state,omitempty"`
	CandidateSelector string                             `json:"selected_by,omitempty"`
	SelectionState    string                             `json:"selection_state,omitempty"`
	PublicationState  string                             `json:"publication_state,omitempty"`
	ApprovedTag       string                             `json:"approved_tag,omitempty"`
	ApprovedPublisher string                             `json:"approved_publisher,omitempty"`
}

// settingsBodyTimeout bounds how long a Settings change may take to arrive
// after its headers.
var settingsBodyTimeout = 10 * time.Second

func serveProviders(w http.ResponseWriter, r *http.Request, host, directory string) {
	view := providerView{
		Configured: directory != "", Settings: providerconfig.Snapshot{Config: providerconfig.Empty()},
		Routes: providerconfig.Routes(), ConnectOpenAI: directory != "" && broker.ConnectAvailable(),
	}
	var budgetRevision *string
	var err error
	if r.Method == http.MethodPut || r.Method == http.MethodPost {
		if directory == "" || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://"+host {
			http.Error(w, "This session cannot edit provider settings.", http.StatusForbidden)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
			http.Error(w, "Provider settings require JSON.", http.StatusUnsupportedMediaType)
			return
		}
		const maxRequest = jsoninput.MaxBytes
		// MaxBytesReader bounds size, not time. Bound the body read so a
		// stalled client releases its connection. After a complete read,
		// clear the deadline so it cannot cancel the request while the save
		// runs. After a failed read, keep it: the server drains an unread
		// body before replying, and that drain must not wait forever.
		control := http.NewResponseController(w)
		if err := control.SetReadDeadline(time.Now().Add(settingsBodyTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			http.Error(w, "Provider settings could not be read.", http.StatusInternalServerError)
			return
		}
		body, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
		if readErr == nil {
			if err := control.SetReadDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
				http.Error(w, "Provider settings could not be read.", http.StatusInternalServerError)
				return
			}
		}
		var change struct {
			providerconfig.Snapshot
			PreviewInvolvement bool                            `json:"preview_involvement,omitempty"`
			BudgetRevision     *string                         `json:"budget_revision,omitempty"`
			Approvals          []providerconfig.PolicyApproval `json:"policy_approvals,omitempty"`
		}
		if readErr != nil || jsoninput.DecodeBounded(body, &change, maxRequest) != nil {
			http.Error(w, "Invalid provider settings.", http.StatusBadRequest)
			return
		}
		if change.PreviewInvolvement && r.Method != http.MethodPost {
			http.Error(w, "Preview requires POST.", http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodPost {
			var previous providerconfig.Snapshot
			previous, err = providerconfig.Load(directory)
			if err == nil && previous.Revision != change.Revision {
				err = providerconfig.ErrConflict
			}
			if err == nil {
				var plan any
				if change.PreviewInvolvement {
					plan, err = providerconfig.PreviewInvolvement(previous, change.Config)
				} else {
					plan, err = providerconfig.PreviewPolicyChanges(previous, change.Config)
				}
				if err == nil {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(plan)
					return
				}
			}
		} else {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			budgetRevision = change.BudgetRevision
			view.Settings, err = providerconfig.SaveWithPolicyApprovals(ctx, directory, change.Revision, change.Config, change.Approvals)
		}
	} else if directory != "" {
		view.Settings, err = providerconfig.Load(directory)
	}
	switch {
	case errors.Is(err, providerconfig.ErrConflict):
		http.Error(w, "Settings changed. Reload before editing again.", http.StatusConflict)
	case errors.Is(err, providerconfig.ErrInvalid):
		http.Error(w, "Invalid provider settings.", http.StatusBadRequest)
	case errors.Is(err, providerconfig.ErrDenied):
		http.Error(w, "Release policy changes require signatures from the previous policy editors.", http.StatusForbidden)
	case err != nil:
		http.Error(w, "Provider settings are unavailable. Check the saved revision before retrying.", http.StatusServiceUnavailable)
	default:
		if directory != "" {
			if budgetRevision != nil && view.Settings.Config.Budget != nil {
				view.Budget, _ = providerconfig.ApplySavedBudget(r.Context(), directory, view.Settings.Revision, *budgetRevision)
			} else {
				view.Budget, _ = broker.Budget(r.Context(), nil)
			}
			if view.Budget != nil && view.Settings.Config.Budget != nil {
				pin, e := contracts.Digest(view.Settings.Config.Budget)
				view.BudgetActive = e == nil && pin == view.Budget.PolicySHA256
			}
		}
		// Release calendars are derived from the saved policy. Repository
		// selections and saving settings remain usable if readback fails.
		view.ReleaseCalendars = view.Settings.ReleaseCalendars(time.Now())
		for _, calendar := range view.ReleaseCalendars {
			if calendar.Latest == nil {
				continue
			}
			record, err := providerconfig.ReadProposal(directory, calendar.Scope, calendar.Latest.Cutoff)
			switch {
			case err != nil:
				view.ReleaseProposals = append(view.ReleaseProposals, releaseProposalReadback{Scope: calendar.Scope, State: "unconfirmed"})
			case record != nil:
				state := "retained"
				if record.Settings != calendar.Revision {
					state = "earlier_settings"
				}
				readback := releaseProposalReadback{Scope: calendar.Scope, State: state, Proposal: record}
				readback.LocalReview, err = providerconfig.ReadLocalReview(directory, view.Settings, *record, time.Now())
				if err != nil {
					readback.LocalReviewState = "unconfirmed"
				}
				if state == "retained" {
					selection, err := providerconfig.ReadCandidateSelection(directory, view.Settings, *record)
					if err != nil {
						readback.SelectionState = "unconfirmed"
					} else if selection != nil {
						readback.SelectionState = "selected"
						readback.CandidateSelector = selection.Selection.Principal
						approval, err := providerconfig.ReadPublicationApproval(directory, view.Settings, *record)
						if err != nil {
							readback.PublicationState = "unconfirmed"
						} else if approval != nil {
							readback.PublicationState = "authorized"
							readback.ApprovedTag, readback.ApprovedPublisher = approval.Publication.Tag, approval.Publication.Publisher
						}
					}
				}
				view.ReleaseProposals = append(view.ReleaseProposals, readback)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(view)
	}
}

type nativeConnection struct {
	mu      sync.Mutex
	attempt uint64
	state   string
	// fileCheck makes each sign-in this connection starts leave a pending
	// credential-file check; checkAttempt is the attempt it covers, or 0.
	// Keeping it here, not in the page, survives a reload or a lost reply.
	fileCheck    bool
	checkAttempt uint64
	// confirmation is a single-use token the operator returns to replace an
	// existing credential. It is bound to this provider and expires.
	confirmation        string
	confirmationExpires time.Time
	// confirmationStatus is the state the operator was warned about.
	confirmationStatus string
}

const (
	confirmationHeader   = "X-Factory-Replace-Confirmation"
	confirmationLifetime = 2 * time.Minute
)

type openNativePrompt func(context.Context) (<-chan string, error)

// openAIPrompt is one native broker prompt the console can open, with the
// outcomes it can report. The path chooses the prompt; the request carries
// nothing else.
type openAIPrompt struct {
	open       openNativePrompt
	reportable []string
}

var openAIPrompts = map[string]openAIPrompt{
	"/api/providers/connect-openai": {broker.StartConnect, []string{"ready", "unconfirmed", "canceled"}},
	"/api/providers/replace-openai": {broker.StartReplace, []string{"ready", "unconfirmed", "canceled"}},
	"/api/providers/remove-openai":  {broker.StartRemove, []string{"removed", "unconfirmed", "canceled"}},
}

// reserveSignIn claims a provider's sign-in slot, across every console run by
// this account, before the server reads its status.
type reserveSignIn func() (*subscription.Reservation, error)

// openSignIn starts a vendor sign-in and takes ownership of the reservation.
// before is the status the server read, while holding it, and the operator
// confirmed; the sign-in does not read it again.
type openSignIn func(ctx context.Context, reservation *subscription.Reservation, before string) (<-chan string, error)

func signInError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, subscription.ErrBusy):
		http.Error(w, "A sign-in for this provider is already open.", http.StatusConflict)
	case errors.Is(err, subscription.ErrStopUnconfirmed):
		http.Error(w, "An earlier sign-in for this provider could not be confirmed stopped. Restart the console.", http.StatusConflict)
	case errors.Is(err, subscription.ErrInspectionUnavailable):
		http.Error(w, "The console cannot list processes on this computer with /usr/bin/pgrep, so it cannot confirm a sign-in ended. Sign in with the harness directly.", http.StatusServiceUnavailable)
	default:
		http.Error(w, "The vendor sign-in is unavailable on this computer.", http.StatusServiceUnavailable)
	}
}

// serveOpenAI opens one native broker prompt, or reports the latest one's
// outcome. Without reportable outcomes it reports a key connection's.
func (connection *nativeConnection) serveOpenAI(w http.ResponseWriter, r *http.Request, host, directory string, open openNativePrompt, reportable ...string) {
	if len(reportable) == 0 {
		reportable = []string{"ready", "unconfirmed", "canceled"}
	}
	if directory == "" {
		http.Error(w, "This session cannot open the provider prompt.", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodPost && (len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://"+host) {
		http.Error(w, "This session cannot open the provider prompt.", http.StatusForbidden)
		return
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.URL.RawQuery != "" {
		http.Error(w, "Open the macOS prompt to enter the key.", http.StatusBadRequest)
		return
	}
	connection.mu.Lock()
	defer connection.mu.Unlock()
	if r.Method == http.MethodGet {
		attempt := r.Header.Get("X-Factory-Connect-Attempt")
		if connection.attempt == 0 || len(r.Header.Values("X-Factory-Connect-Attempt")) != 1 ||
			attempt != strconv.FormatUint(connection.attempt, 10) {
			http.Error(w, "Provider prompt attempt is unavailable.", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			State string `json:"state"`
		}{connection.state})
		return
	}
	result, err := open(r.Context())
	if err != nil {
		if errors.Is(err, broker.ErrConnectBusy) {
			http.Error(w, "An OpenAI prompt is already open.", http.StatusConflict)
		} else {
			http.Error(w, "The installed OpenAI prompt is unavailable.", http.StatusServiceUnavailable)
		}
		return
	}
	connection.follow(w, result, reportable...)
}

// follow records a started native attempt. The caller holds the lock.
func (connection *nativeConnection) follow(w http.ResponseWriter, result <-chan string, reportable ...string) {
	connection.attempt++
	attempt := connection.attempt
	connection.state = "pending"
	if connection.fileCheck {
		connection.checkAttempt = attempt
	}
	go func() {
		state := <-result
		if !slices.Contains(reportable, state) {
			state = "failed"
		}
		connection.mu.Lock()
		defer connection.mu.Unlock()
		if connection.attempt == attempt {
			connection.state = state
		}
	}()
	w.Header().Set("X-Factory-Connect-Attempt", strconv.FormatUint(attempt, 10))
	w.WriteHeader(http.StatusAccepted)
}

const signInPath = "/api/providers/sign-in/"

// fileCheckPath reports and acknowledges the credential-file check a Claude
// sign-in leaves.
const fileCheckPath = "/api/providers/sign-in-file-check"

// serveFileCheck reports the pending check, if any, and whether its sign-in
// has ended. A sign-in still pending, or one whose harness could not be
// confirmed stopped, has not ended: Claude Code may yet write its file. A
// POST naming the pending attempt acknowledges an ended check.
func (connection *nativeConnection) serveFileCheck(w http.ResponseWriter, r *http.Request, host string) {
	if r.Method == http.MethodPost && (len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://"+host) {
		http.Error(w, "This session cannot acknowledge the file check.", http.StatusForbidden)
		return
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.URL.RawQuery != "" {
		http.Error(w, "The file check takes no input.", http.StatusBadRequest)
		return
	}
	connection.mu.Lock()
	defer connection.mu.Unlock()
	ended := connection.checkAttempt != 0 && connection.attempt == connection.checkAttempt &&
		connection.state != "pending" && connection.state != subscription.StopUnconfirmed
	attempt := strconv.FormatUint(connection.checkAttempt, 10)
	if r.Method == http.MethodPost {
		switch {
		case connection.checkAttempt == 0 || len(r.Header.Values("X-Factory-Connect-Attempt")) != 1 ||
			r.Header.Get("X-Factory-Connect-Attempt") != attempt:
			http.Error(w, "No such file check is pending.", http.StatusNotFound)
		case !ended:
			http.Error(w, "Check the file once the sign-in has ended.", http.StatusConflict)
		default:
			connection.checkAttempt = 0
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Pending bool   `json:"pending"`
		Attempt string `json:"attempt,omitempty"`
		Ended   bool   `json:"ended"`
	}{connection.checkAttempt != 0, map[bool]string{true: attempt}[connection.checkAttempt != 0], ended})
}

// serveSignIn starts a vendor's own subscription sign-in outside the browser
// and reports its outcome. The request carries no credential or parameter.
// When status is set, the harness is checked again in this serialized path:
// unless it reports signed out, the request must return a fresh confirmation.
func (connection *nativeConnection) serveSignIn(w http.ResponseWriter, r *http.Request, host, directory string,
	status func(context.Context) string, reserve reserveSignIn, open openSignIn) {
	if directory == "" || r.Method == http.MethodPost && (len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://"+host) {
		http.Error(w, "This session cannot open a subscription sign-in.", http.StatusForbidden)
		return
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.URL.RawQuery != "" {
		http.Error(w, "Finish signing in with the vendor.", http.StatusBadRequest)
		return
	}
	connection.mu.Lock()
	defer connection.mu.Unlock()
	if r.Method == http.MethodGet {
		attempt := r.Header.Get("X-Factory-Connect-Attempt")
		if len(r.Header.Values("X-Factory-Connect-Attempt")) == 0 {
			// A page that did not start the latest attempt, for example
			// after a reload, learns it here so it can follow it.
			latest := ""
			if connection.attempt != 0 {
				latest = strconv.FormatUint(connection.attempt, 10)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				Attempt string `json:"attempt"`
				State   string `json:"state"`
			}{latest, connection.state})
			return
		}
		if connection.attempt == 0 || len(r.Header.Values("X-Factory-Connect-Attempt")) != 1 ||
			attempt != strconv.FormatUint(connection.attempt, 10) {
			http.Error(w, "Sign-in attempt is unavailable.", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			State string `json:"state"`
		}{connection.state})
		return
	}
	// A refused start names the attempt current when it was refused, so the
	// page can tell a later attempt's outcome from the refusal.
	w.Header().Set("X-Factory-Latest-Attempt", strconv.FormatUint(connection.attempt, 10))
	if connection.state == "pending" {
		// The attempt reports its outcome only after the adapter has finished
		// with it, so a status read now could miss the credential it saves.
		// Only this refusal is caused by the attempt it names; others, such
		// as another console holding the profile, are not.
		w.Header().Set("X-Factory-Refused-By-Attempt", strconv.FormatUint(connection.attempt, 10))
		http.Error(w, "A sign-in for this provider is already open.", http.StatusConflict)
		return
	}
	// The reservation covers the status check below and the sign-in it
	// authorizes, so another console cannot start one in between.
	reservation, err := reserve()
	if err != nil {
		signInError(w, err)
		return
	}
	opened := false
	defer func() {
		if !opened {
			reservation.Release()
		}
	}()
	current := ""
	if status != nil {
		presented := r.Header.Get(confirmationHeader)
		valid := len(r.Header.Values(confirmationHeader)) == 1 && connection.confirmation != "" &&
			time.Now().Before(connection.confirmationExpires) &&
			subtle.ConstantTimeCompare([]byte(presented), []byte(connection.confirmation)) == 1
		warned := connection.confirmationStatus
		connection.confirmation, connection.confirmationStatus = "", ""
		// The harness is read on every request: a confirmation covers only
		// the state it was issued for.
		current = status(r.Context())
		if r.Context().Err() != nil {
			// A cancelled readback reads as unconfirmed and must not
			// authorize a replacement.
			return
		}
		if current == subscription.StopUnconfirmed {
			http.Error(w, "An earlier sign-in for this provider could not be confirmed stopped. Restart the console.", http.StatusConflict)
			return
		}
		if current != subscription.SignedOut && (!valid || current != warned) {
			var secret [24]byte
			if _, err := rand.Read(secret[:]); err != nil {
				http.Error(w, "The vendor sign-in is unavailable on this computer.", http.StatusServiceUnavailable)
				return
			}
			connection.confirmation = base64.RawURLEncoding.EncodeToString(secret[:])
			connection.confirmationExpires = time.Now().Add(confirmationLifetime)
			connection.confirmationStatus = current
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPreconditionRequired)
			_ = json.NewEncoder(w).Encode(struct {
				Status       string `json:"status"`
				Confirmation string `json:"confirmation"`
			}{current, connection.confirmation})
			return
		}
	}
	opened = true
	result, err := open(r.Context(), reservation, current)
	if err != nil {
		signInError(w, err)
		return
	}
	connection.follow(w, result, "ready", "unconfirmed", "opened", "expired", subscription.HarnessError, subscription.StopUnconfirmed)
}

func serveSubscriptions(w http.ResponseWriter, r *http.Request, directory string, read func(context.Context) []subscription.Account) {
	if directory == "" {
		http.Error(w, "This session has no provider settings directory.", http.StatusForbidden)
		return
	}
	if r.URL.RawQuery != "" {
		http.Error(w, "Subscription status takes no parameters.", http.StatusBadRequest)
		return
	}
	accounts := read(r.Context())
	if accounts == nil {
		http.Error(w, "Subscription status is unavailable.", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(accounts)
}

func serveProviderReadiness(w http.ResponseWriter, r *http.Request, directory string) {
	if directory == "" {
		http.Error(w, "This session has no provider settings directory.", http.StatusForbidden)
		return
	}
	query := r.URL.Query()
	report, err := providerconfig.Check(r.Context(), directory, query.Get("revision"), query.Get("connection"))
	switch {
	case errors.Is(err, providerconfig.ErrConflict):
		http.Error(w, "Settings changed. Reload before checking.", http.StatusConflict)
	case errors.Is(err, providerconfig.ErrDenied):
		http.Error(w, "Saved connection not found.", http.StatusNotFound)
	case err != nil:
		http.Error(w, "Provider settings are unavailable.", http.StatusServiceUnavailable)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
	}
}
