// Package dashboard serves the optional local factory operator console.
package dashboard

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/subscription"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

const (
	maxSockets = 8
	maxPages   = 4
)

//go:embed web/*
var assets embed.FS

type snapshot struct {
	Mode             string   `json:"mode"`
	Sources          []source `json:"sources"`
	PreviewRequests  []string `json:"preview_requests,omitempty"`
	EvidenceRequests []string `json:"evidence_requests,omitempty"`
}

type source struct {
	EnrollmentID string                   `json:"enrollment_id,omitempty"`
	ID           int                      `json:"id"`
	Scope        *contracts.Scope         `json:"scope,omitempty"`
	Runs         []contracts.OperatorWork `json:"runs"`
	Error        string                   `json:"error,omitempty"`
	Continuation *historyCursor           `json:"continuation,omitempty"`
}

type historyCursor struct {
	After      string `json:"after"`
	Enrollment string `json:"enrollment"`
}

type listWork func(context.Context, string, string) (contracts.OperatorWorkPage, error)

// Serve binds a short-lived browser session to an ephemeral IPv4 loopback port.
// The terminal prints the URL and a separate access code for the browser.
func Serve(ctx context.Context, sockets []string, demo bool, settings string, evidence EvidenceSource, preview PreviewSource, output io.Writer) error {
	return ServeWithStartupNotice(ctx, sockets, demo, settings, evidence, preview, StartupNoticeSource{}, output)
}

// ServeWithStartupNotice also exposes the scoped startup notice from a local controller service.
func ServeWithStartupNotice(ctx context.Context, sockets []string, demo bool, settings string, evidence EvidenceSource, preview PreviewSource, notice StartupNoticeSource, output io.Writer) error {
	if (notice.Control != nil && notice.Lookup == nil) || notice.Lookup != nil && (demo || !notice.Binding.Valid()) {
		return errors.New("use a valid live startup notice source")
	}
	if (demo && len(sockets) > 0) || (!demo && len(sockets) == 0 && settings == "" && notice.Lookup == nil) || len(sockets) > maxSockets {
		return errors.New("use --demo, --settings, a startup notice source, or one to eight operator sockets")
	}
	if settings != "" {
		if demo {
			return errors.New("demo mode uses its own synthetic settings")
		}
		if _, err := providerconfig.Load(settings); err != nil {
			return errors.New("could not read the owner-only provider settings directory")
		}
	}
	seen := make(map[string]bool, len(sockets))
	for _, path := range sockets {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(path) > 103 || seen[path] {
			return errors.New("operator sockets must be distinct, short absolute paths")
		}
		seen[path] = true
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	host := listener.Addr().String()
	prompts := newSubscriptionPrompts(ctx)
	defer prompts.close()
	server := &http.Server{
		Handler:           handlerWithStartupNotice(prompts, host, token, sockets, demo, settings, operator.List, evidence, preview, notice),
		ReadHeaderTimeout: 3 * time.Second,
		WriteTimeout:      47 * time.Second,
		IdleTimeout:       8 * time.Second,
		MaxHeaderBytes:    8192,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	if _, err := fmt.Fprintf(output, "Factory console: http://%s/\nAccess code: %s\nKeep this terminal open. Press Ctrl+C to stop.\n", host, token); err != nil {
		return err
	}
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func handler(prompts *subscriptionPrompts, host, token string, sockets []string, demo bool, settings string, list listWork, evidence EvidenceSource, preview PreviewSource) http.Handler {
	return handlerWithStartupNotice(prompts, host, token, sockets, demo, settings, list, evidence, preview, StartupNoticeSource{})
}

func handlerWithStartupNotice(prompts *subscriptionPrompts, host, token string, sockets []string, demo bool, settings string, list listWork, evidence EvidenceSource, preview PreviewSource, notice StartupNoticeSource) http.Handler {
	inFlight := make(chan struct{}, 1)
	evidenceInFlight := make(chan struct{}, 1)
	reviewInFlight := make(chan struct{}, 1)
	// The three OpenAI prompt actions share one attempt record: the broker
	// opens one prompt at a time.
	connect := &nativeConnection{}
	probe := &subscriptionProbe{prompts: prompts, read: subscription.Accounts}
	signIns := map[string]*nativeConnection{}
	for _, id := range []string{subscription.Claude, subscription.Codex, subscription.Gemini} {
		// Claude Code can fall back to a plaintext credential file, so each
		// Claude sign-in leaves a file check for the operator to acknowledge.
		signIns[signInPath+id] = &nativeConnection{fileCheck: id == subscription.Claude}
	}
	fileCheck := signIns[signInPath+subscription.Claude]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.Host != host {
			http.Error(w, "This console requires its exact loopback address.", http.StatusMisdirectedRequest)
			return
		}
		signIn := signIns[r.URL.Path]
		checkFile := r.URL.Path == fileCheckPath
		openAI, openAIAction := openAIPrompts[r.URL.Path]
		providerConnect := openAIAction || signIn != nil || checkFile
		providerEdit := r.URL.Path == "/api/providers" && (r.Method == http.MethodPut || r.Method == http.MethodPost)
		runControl := r.URL.Path == "/api/run-control"
		controllerRequest := r.URL.Path == "/api/startup-notice" || r.URL.Path == noticeClaimPath || runControl
		if r.Method != http.MethodGet && !providerEdit && !((controllerRequest || providerConnect) && r.Method == http.MethodPost) {
			w.Header().Set("Allow", http.MethodGet)
			if controllerRequest {
				w.Header().Set("Allow", "GET, POST")
			}
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		evidenceRead := r.URL.Path == "/api/work/review" || r.URL.Path == "/api/work/preview" || r.URL.Path == "/api/work/export"
		if r.URL.Path == "/api/work" || r.URL.Path == "/api/providers" || r.URL.Path == "/api/providers/readiness" ||
			r.URL.Path == "/api/providers/subscriptions" || providerConnect || evidenceRead || controllerRequest ||
			r.URL.Path == "/api/releases/reviews" || r.URL.Path == "/api/releases/build" || r.URL.Path == "/api/releases/publication" || r.URL.Path == "/api/releases/merge-protection" {
			if len(r.Header.Values("Authorization")) != 1 ||
				subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
				http.Error(w, "Connect using the access code printed by factory gui.", http.StatusUnauthorized)
				return
			}
			if controllerRequest {
				if runControl {
					notice.serveRunControl(w, r, host)
					return
				}
				notice.serve(w, r, host)
				return
			}
			if evidenceRead {
				select {
				case evidenceInFlight <- struct{}{}:
					defer func() { <-evidenceInFlight }()
				default:
					http.Error(w, "An evidence readback is already in progress. Try again.", http.StatusTooManyRequests)
					return
				}
				switch r.URL.Path {
				case "/api/work/preview":
					serveDeliveryPreview(w, r, sockets, demo, preview)
				case "/api/work/export":
					serveEvidenceExport(w, r, sockets, demo, evidence.Export)
				default:
					serveCandidateReview(w, r, sockets, demo, evidence.Review)
				}
				return
			}
			if r.URL.Path == "/api/providers/readiness" {
				serveProviderReadiness(w, r, settings)
				return
			}
			if r.URL.Path == "/api/providers/subscriptions" {
				serveSubscriptions(w, r, settings, probe.accounts)
				return
			}
			if checkFile {
				fileCheck.serveFileCheck(w, r, host)
				return
			}
			if signIn != nil {
				id := strings.TrimPrefix(r.URL.Path, signInPath)
				var status func(context.Context) string
				if id != subscription.Gemini {
					// Opening Antigravity replaces nothing; the CLIs can.
					status = func(ctx context.Context) string { return prompts.status(ctx, id) }
				}
				reserve := func() (*subscription.Reservation, error) { return subscription.Reserve(id) }
				signIn.serveSignIn(w, r, host, settings, status, reserve,
					func(request context.Context, reservation *subscription.Reservation, before string) (<-chan string, error) {
						return prompts.start(request, reservation, before)
					})
				return
			}
			if openAIAction {
				connect.serveOpenAI(w, r, host, settings, openAI.open, openAI.reportable...)
				return
			}
			if r.URL.Path == "/api/providers" {
				serveProviders(w, r, host, settings)
				return
			}
			switch r.URL.Path {
			case "/api/releases/reviews", "/api/releases/build", "/api/releases/publication", "/api/releases/merge-protection":
				select {
				case reviewInFlight <- struct{}{}:
					defer func() { <-reviewInFlight }()
				default:
					http.Error(w, "A release readback is already in progress.", http.StatusTooManyRequests)
					return
				}
				switch r.URL.Path {
				case "/api/releases/build":
					serveReleaseBuild(w, r, settings)
				case "/api/releases/merge-protection":
					serveMergeProtection(w, r, settings)
				case "/api/releases/publication":
					serveReleasePublication(w, r, settings)
				default:
					serveReleaseReviews(w, r, settings)
				}
				return
			}
			select {
			case inFlight <- struct{}{}:
				defer func() { <-inFlight }()
			default:
				http.Error(w, "A refresh is already in progress.", http.StatusTooManyRequests)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 14*time.Second)
			defer cancel()
			if r.URL.RawQuery != "" {
				serveHistoryPage(ctx, w, r, sockets, list)
				return
			}
			report := demoSnapshot(time.Now().UTC())
			if !demo {
				report = snapshot{Mode: "live", Sources: make([]source, len(sockets)), PreviewRequests: preview.Requests,
					EvidenceRequests: evidence.Requests}
				var readers sync.WaitGroup
				for index, socket := range sockets {
					readers.Go(func() { report.Sources[index] = readSource(ctx, index+1, socket, list, historyCursor{}) })
				}
				readers.Wait()
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(report)
			return
		}
		var name, media string
		switch r.URL.Path {
		case "/":
			name, media = "index.html", "text/html; charset=utf-8"
		case "/console.css":
			name, media = "console.css", "text/css; charset=utf-8"
		case "/console.js":
			name, media = "console.js", "text/javascript; charset=utf-8"
		default:
			http.NotFound(w, r)
			return
		}
		body, err := assets.ReadFile("web/" + name)
		if err != nil {
			http.Error(w, "Console asset unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", media)
		_, _ = w.Write(body)
	})
}

func serveHistoryPage(ctx context.Context, w http.ResponseWriter, r *http.Request, sockets []string, list listWork) {
	query := r.URL.Query()
	id, err := strconv.Atoi(query.Get("source"))
	cursor := historyCursor{After: query.Get("after"), Enrollment: query.Get("enrollment")}
	if err != nil || id < 1 || id > len(sockets) || cursor.After == "" || !contracts.ValidOperatorCursor(cursor.After) ||
		!contracts.IsDigest(cursor.Enrollment) {
		http.Error(w, "Select a repository with more run history.", http.StatusBadRequest)
		return
	}
	page := readSource(ctx, id, sockets[id-1], list, cursor)
	if page.Error != "" {
		http.Error(w, page.Error, http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(page)
}

func readSource(ctx context.Context, id int, path string, list listWork, cursor historyCursor) source {
	out := source{ID: id, Runs: []contracts.OperatorWork{}}
	after, expected := cursor.After, cursor.Enrollment
	for range maxPages {
		page, err := list(ctx, path, after)
		if err != nil || !page.CheckCursor(after) {
			out.Error = "The operator socket could not supply a verified work page."
			return out
		}
		key := fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s", id, page.Scope.ProjectID, page.Scope.RepositoryID, page.Scope.SourceID, page.EpochID)
		fingerprint := contracts.SHA256([]byte(key))
		if expected != "" && fingerprint != expected {
			return source{ID: id, Runs: []contracts.OperatorWork{}, Error: "The enrollment changed during refresh. Try again."}
		}
		// The same enrollment can be visible over multiple sockets. The
		// pagination cursor remains bound to one socket, the inbox does not.
		out.EnrollmentID = contracts.SHA256([]byte(fmt.Sprintf("inbox\x00%s\x00%s\x00%s\x00%s", page.Scope.ProjectID, page.Scope.RepositoryID, page.Scope.SourceID, page.EpochID)))
		out.Scope, expected = &page.Scope, fingerprint
		out.Runs = append(out.Runs, page.Items...)
		after = page.NextAfter
		if after == "" {
			return out
		}
	}
	out.Continuation = &historyCursor{After: after, Enrollment: expected}
	return out
}

func demoSnapshot(now time.Time) snapshot {
	demo := snapshot{Mode: "demo"}
	repositories := []string{"factory-core", "operator-kit", "worker-sandbox"}
	for i, repo := range repositories {
		demo.Sources = append(demo.Sources, source{
			ID: i + 1, Scope: &contracts.Scope{
				ProjectID: "demo-workspace", RepositoryID: repo, SourceID: "sample-tasks",
			}, Runs: []contracts.OperatorWork{},
		})
	}
	type example struct {
		repository          int
		task, state, reason string
		actions             []string
	}
	examples := []example{
		{0, "Guard release artifact publishing", "waiting-for-review", "The verified candidate is waiting for an owner decision.", []string{"approve", "request-changes"}},
		{1, "Add workspace readiness checks", "running", "The isolated builder is preparing a candidate.", []string{"cancel"}},
		{2, "Tighten worker resource limits", "waiting-for-checks", "The verifier is checking memory and timeout behavior.", []string{"cancel"}},
		{0, "Verify checkpoint recovery", "handed-off", "The reviewed candidate bundle is ready.", nil},
		{1, "Document operator setup", "waiting-for-input", "The builder needs an approved launch plan.", []string{"prepare-attempt"}},
		{2, "Normalize fixture exit codes", "failed", "The fixture returned an unexpected exit status.", nil},
		{0, "Pin release manifest schema", "succeeded", "The workflow accepted the verified output.", nil},
	}
	for i, example := range examples {
		task := strings.ReplaceAll(strings.ToLower(example.task), " ", "-")
		run := contracts.OperatorWork{
			TaskID: task, SubmissionID: fmt.Sprintf("demo-%03d", i+41),
			Run:   contracts.RunRef{WorkflowID: "demo-" + task, RunID: fmt.Sprintf("demo-run-%03d", i+41)},
			State: example.state, Reason: example.reason, IssuedAt: now.Add(-time.Duration(8+i*19) * time.Minute),
			RequestSHA256: contracts.SHA256([]byte(task)), PermittedNextActions: append([]string{}, example.actions...),
		}
		if example.state == "waiting-for-review" || example.state == "handed-off" {
			run.EvidenceSHA256 = contracts.SHA256([]byte("evidence:" + task))
			run.CandidateRevision = contracts.SHA256([]byte("candidate:" + task))
		}
		if example.state == "waiting-for-input" {
			demo.PreviewRequests = append(demo.PreviewRequests, run.RequestSHA256)
		}
		if example.state == "handed-off" || example.state == "succeeded" {
			run.ArtifactSHA256 = contracts.SHA256([]byte("artifact:" + task))
			demo.EvidenceRequests = append(demo.EvidenceRequests, run.RequestSHA256)
		}
		demo.Sources[example.repository].Runs = append(demo.Sources[example.repository].Runs, run)
	}
	return demo
}
