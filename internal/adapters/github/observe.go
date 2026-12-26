// Package github observes existing GitHub drafts, checks, and reviews.
package github

import (
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	apiOrigin  = "https://api.github.com"
	apiVersion = "2026-03-10"
	timeout    = 15 * time.Second
	maxBody    = 2 << 20
	pageSize   = 50
	maxPages   = 4
	maxSuites  = 1000
)

var (
	ownerName      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	repositoryName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	revision       = regexp.MustCompile(`^[0-9a-f]{1,128}$`)
	refPart        = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,127}$`)
	nextLink       = regexp.MustCompile(`(?:^|,)\s*<[^>]+>\s*;\s*rel="next"(?:\s*,|\s*$)`)
)

// Target is reviewed by the operator independently of the candidate. String
// encoding preserves exact numeric IDs when files pass through JSON tooling.
type Target struct {
	SchemaVersion    int             `json:"schema_version"`
	Scope            contracts.Scope `json:"scope"`
	EnrollmentSHA256 string          `json:"enrollment_sha256"`
	Owner            string          `json:"owner"`
	Repository       string          `json:"repository"`
	RepositoryID     uint64          `json:"repository_id,string"`
	DraftNumber      uint64          `json:"draft_number,string"`
	DraftID          uint64          `json:"draft_id,string"`
	BaseBranch       string          `json:"base_branch"`
	BaseSHA          string          `json:"base_sha"`
	HeadRepositoryID uint64          `json:"head_repository_id,string"`
	HeadBranch       string          `json:"head_branch"`
	HeadSHA          string          `json:"head_sha"`
	CheckName        string          `json:"check_name"`
	CheckAppID       uint64          `json:"check_app_id,string"`
	Deadline         time.Time       `json:"deadline"`
}

type Observation struct {
	SchemaVersion int       `json:"schema_version"`
	Target        Target    `json:"target"`
	State         string    `json:"state"`
	Reason        string    `json:"reason"`
	ObservedAt    time.Time `json:"observed_at"`
	APIRequests   int       `json:"api_requests"`
	CheckPages    int       `json:"check_pages"`
	Check         *Check    `json:"check,omitempty"`
	Reviews       *Reviews  `json:"reviews,omitempty"`
}

type Check struct {
	ID          uint64     `json:"id,string"`
	Name        string     `json:"name"`
	AppID       uint64     `json:"app_id,string"`
	HeadSHA     string     `json:"head_sha"`
	Status      string     `json:"status"`
	Conclusion  string     `json:"conclusion,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

type repository struct {
	ID       uint64 `json:"id"`
	FullName string `json:"full_name"`
}

type gitRef struct {
	Repo repository `json:"repo"`
	Ref  string     `json:"ref"`
	SHA  string     `json:"sha"`
}

type pull struct {
	ID     uint64 `json:"id"`
	Number uint64 `json:"number"`
	Base   gitRef `json:"base"`
	Head   gitRef `json:"head"`
	Draft  *bool  `json:"draft"`
	Merged *bool  `json:"merged"`
	State  string `json:"state"`
}

type checkRun struct {
	ID          uint64     `json:"id"`
	Name        string     `json:"name"`
	ExternalID  string     `json:"external_id"`
	HeadSHA     string     `json:"head_sha"`
	Status      string     `json:"status"`
	Conclusion  string     `json:"conclusion"`
	CompletedAt *time.Time `json:"completed_at"`
	Output      struct {
		AnnotationsCount *int `json:"annotations_count"`
	} `json:"output"`
	App struct {
		ID uint64 `json:"id"`
	} `json:"app"`
	PullRequests []pull `json:"pull_requests"`
}

func validRef(ref string) bool {
	if len(ref) > 256 || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".") {
		return false
	}
	for part := range strings.SplitSeq(ref, "/") {
		if !refPart.MatchString(part) || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func (t Target) validateTarget(e contracts.Enrollment) error {
	if err := e.Validate(e.IssuedAt); err != nil {
		return err
	}
	digest, err := contracts.Digest(e)
	if err != nil || t.EnrollmentSHA256 != digest || t.Scope != e.Scope || t.BaseSHA != e.BaseRevision {
		return contracts.Reject(contracts.CodeConflict, "draft target differs from its enrolled repository and base")
	}
	if t.SchemaVersion != contracts.Version || !ownerName.MatchString(t.Owner) ||
		!repositoryName.MatchString(t.Repository) || t.Repository == "." || t.Repository == ".." ||
		t.RepositoryID == 0 || t.HeadRepositoryID == 0 || t.CheckAppID == 0 ||
		!revision.MatchString(t.BaseSHA) || !revision.MatchString(t.HeadSHA) || !validRef(t.BaseBranch) ||
		!validRef(t.HeadBranch) || t.BaseBranch == t.HeadBranch || t.BaseSHA == t.HeadSHA ||
		len(t.CheckName) > 256 || strings.TrimSpace(t.CheckName) != t.CheckName || t.CheckName == "" ||
		strings.ContainsAny(t.CheckName, "\r\n\x00") || t.Deadline.IsZero() || t.Deadline.Location() != time.UTC {
		return contracts.Reject(contracts.CodeInvalid, "draft target requires exact repository, revisions, branches, producer and UTC deadline")
	}
	return nil
}

func (t Target) validate(e contracts.Enrollment) error {
	if err := t.validateTarget(e); err != nil {
		return err
	}
	if t.DraftID == 0 || t.DraftNumber == 0 {
		return contracts.Reject(contracts.CodeInvalid, "observation requires the exact existing draft number and ID")
	}
	return nil
}

// Observe performs anonymous readback against the fixed public GitHub API.
// No result from this observer confers authority to publish or merge.
func Observe(ctx context.Context, e contracts.Enrollment, target Target) (Observation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeDraft(ctx, e, target, client, apiOrigin, time.Now, false)
}

func anonymousClient() *http.Client {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	transport := &http.Transport{DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second,
		MaxResponseHeaderBytes: 64 << 10, Protocols: protocols}
	return &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type probe struct {
	client               *http.Client
	origin               string
	count                int
	now                  func() time.Time
	rateLimits           []time.Time
	inspectRateLimitBody bool
}

// Response hyperlinks only indicate that another page exists. Each next
// URL is generated from trusted target fields and the bounded page counter.
func (p *probe) get(ctx context.Context, path string, out any) (http.Header, string) {
	if r, ok := ctx.Value(reviewReadKey{}).(reviewReader); ok {
		if p.origin != apiOrigin {
			return nil, "review_origin_unconfirmed"
		}
		p.count++
		return r.get(ctx, path, out)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.origin+path, nil)
	if err != nil {
		return nil, "request_unavailable"
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", "nw-agentic-factory-draft-observer")
	p.count++
	response, err := p.client.Do(req)
	if err != nil {
		return nil, "request_unavailable"
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		var limitBody io.Reader
		if p.inspectRateLimitBody {
			limitBody = response.Body
		}
		if isGitHubRateLimit(response.StatusCode, response.Header, limitBody) {
			when := time.Now()
			if p.now != nil {
				when = p.now()
			}
			p.rateLimits = append(p.rateLimits, githubRetryAt(response.Header, when))
		}
		return nil, "access_or_rate_limit"
	case http.StatusNotFound:
		return nil, "resource_unavailable"
	case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return nil, "resource_redirected"
	default:
		return nil, "unexpected_response"
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err != nil || len(data) > maxBody || json.Unmarshal(data, out) != nil {
		return nil, "response_unconfirmed"
	}
	return response.Header, ""
}

func isGitHubRateLimit(status int, headers http.Header, body io.Reader) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	if status != http.StatusForbidden {
		return false
	}
	if headers.Get("X-RateLimit-Remaining") == "0" || headers.Get("Retry-After") != "" {
		return true
	}
	if body == nil {
		return false
	}
	// GitHub can report a secondary limit only in the 403 JSON message.
	// Read a small bounded body only on this ambiguous error path.
	const maxRateLimitMessage = 4096
	raw, err := io.ReadAll(io.LimitReader(body, maxRateLimitMessage+1))
	if err != nil || len(raw) > maxRateLimitMessage {
		return false
	}
	var payload struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return false
	}
	message := strings.ToLower(payload.Message)
	return strings.Contains(message, "secondary rate limit") ||
		strings.Contains(message, "api rate limit exceeded") ||
		strings.Contains(message, "abuse detection mechanism")
}

func (p *probe) retryAt(now time.Time) time.Time {
	var retry time.Time
	for _, next := range p.rateLimits {
		if next.After(now) && next.After(retry) {
			retry = next
		}
	}
	return retry
}

func githubRetryAt(headers http.Header, now time.Time) time.Time {
	var retry time.Time
	if headers.Get("X-RateLimit-Remaining") == "0" {
		if seconds, err := strconv.ParseInt(headers.Get("X-RateLimit-Reset"), 10, 64); err == nil && seconds > 0 && seconds <= now.Add(24*time.Hour).Unix() {
			retry = time.Unix(seconds, 0).UTC()
		}
	}
	var after time.Time
	value := headers.Get("Retry-After")
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil && seconds <= 86_400 {
		after = now.Add(time.Duration(seconds) * time.Second)
	} else if instant, err := http.ParseTime(value); err == nil && instant.Before(now.Add(24*time.Hour)) {
		after = instant
	}
	if after.After(retry) {
		retry = after
	}
	if !retry.After(now) {
		return time.Time{}
	}
	return retry.UTC()
}

func (t Target) matchPull(p pull, draftDisposition bool) string {
	switch {
	case p.ID != t.DraftID || p.Number != t.DraftNumber:
		return "draft_identity_changed"
	case p.Base.Repo.ID != t.RepositoryID || p.Head.Repo.ID != t.HeadRepositoryID:
		return "draft_repository_changed"
	case draftDisposition && *p.Merged:
		return "pull_request_merged"
	case draftDisposition && p.State == "closed":
		return "pull_request_closed"
	case draftDisposition && !*p.Draft:
		return "pull_request_open_not_draft"
	case p.Base.Ref != t.BaseBranch || p.Base.SHA != t.BaseSHA:
		return "draft_base_changed"
	case p.Head.Ref != t.HeadBranch || p.Head.SHA != t.HeadSHA:
		return "draft_head_changed"
	}
	return ""
}

func observeDraft(ctx context.Context, e contracts.Enrollment, t Target, client *http.Client, origin string,
	now func() time.Time, includeReviews bool) (Observation, error) {
	return observeDraftAt(ctx, e, t, client, origin, now, includeReviews, t.HeadSHA)
}

// Keep reviews and refs bound to the candidate. A generated test revision
// must still be the open draft's merge commit on both sides of the read.
func observeDraftAt(ctx context.Context, e contracts.Enrollment, t Target, client *http.Client, origin string,
	now func() time.Time, includeReviews bool, tested string) (out Observation, err error) {
	if err := t.validate(e); err != nil {
		return out, err
	}
	out = Observation{SchemaVersion: contracts.Version, Target: t}
	requests := probe{client: client, origin: origin}
	defer func() {
		out.ObservedAt, out.APIRequests = now().UTC(), requests.count
	}()
	set := func(state, reason string) {
		out.State, out.Reason = state, reason
	}
	if t.HeadRepositoryID != t.RepositoryID {
		set("unsupported", "fork_head")
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	repoPath := "/repos/" + t.Owner + "/" + t.Repository
	prPath := repoPath + "/pulls/" + strconv.FormatUint(t.DraftNumber, 10)
	var repo repository
	if _, why := requests.get(ctx, repoPath, &repo); why != "" {
		set("unconfirmed", why)
		return out, nil
	}
	if repo.ID == 0 || repo.FullName == "" {
		set("unconfirmed", "repository_identity_unconfirmed")
		return out, nil
	}
	if repo.ID != t.RepositoryID || !strings.EqualFold(repo.FullName, t.Owner+"/"+t.Repository) {
		set("blocked", "repository_identity_changed")
		return out, nil
	}
	readDraft := func() bool {
		var pr struct {
			pull
			MergeCommitSHA string `json:"merge_commit_sha"`
		}
		if _, why := requests.get(ctx, prPath, &pr); why != "" {
			set("unconfirmed", why)
			return false
		}
		if pr.Merged == nil || (pr.State != "open" && pr.State != "closed") ||
			(pr.State == "open" && (pr.Draft == nil || *pr.Merged)) {
			set("unconfirmed", "draft_state_unconfirmed")
			return false
		}
		if why := t.matchPull(pr.pull, true); why != "" {
			set("blocked", why)
			return false
		}
		if tested != t.HeadSHA && (!revision.MatchString(tested) || len(tested) != len(t.HeadSHA) || pr.MergeCommitSHA != tested) {
			set("blocked", "draft_test_revision_changed")
			return false
		}
		return true
	}
	if !readDraft() {
		return out, nil
	}
	candidates, pages, state, reason := readChecksAt(ctx, &requests, repoPath, t, tested)
	out.CheckPages = pages
	if reason != "" && !includeReviews {
		set(state, reason)
		return out, nil
	}
	var reviews Reviews
	if includeReviews {
		reviews = readReviews(ctx, &requests, prPath, t.HeadSHA, now)
	}
	for _, branch := range []struct {
		name, sha, changed string
	}{{t.BaseBranch, t.BaseSHA, "draft_base_changed"}, {t.HeadBranch, t.HeadSHA, "draft_head_changed"}} {
		var ref struct {
			Name   string `json:"ref"`
			Object struct {
				SHA  string `json:"sha"`
				Type string `json:"type"`
			} `json:"object"`
		}
		name := "refs/heads/" + branch.name
		if _, why := requests.get(ctx, repoPath+"/git/ref/heads/"+branch.name, &ref); why != "" {
			set("unconfirmed", why)
			return out, nil
		}
		if ref.Name != name || ref.Object.Type != "commit" || !revision.MatchString(ref.Object.SHA) {
			set("unconfirmed", "branch_identity_unconfirmed")
			return out, nil
		}
		if ref.Object.SHA != branch.sha {
			set("blocked", branch.changed)
			return out, nil
		}
	}
	if !readDraft() {
		return out, nil
	}
	if includeReviews {
		out.Reviews = &reviews
	}
	if reason != "" {
		set(state, reason)
		return out, nil
	}
	switch len(candidates) {
	case 0:
		if now().Before(t.Deadline) {
			set("missing", "expected_check_not_observed_on_head")
		} else {
			set("timed_out", "deadline_without_expected_check")
		}
	case 1:
		out.Check, state, reason = evaluateCheckAt(t, candidates[0], tested, now())
		set(state, reason)
	default:
		set("ambiguous", "multiple_runs_for_expected_check")
	}
	return out, nil
}

func readDraftChecks(ctx context.Context, requests *probe, repoPath string, t Target) ([]checkRun, int, string, string) {
	return readChecksAt(ctx, requests, repoPath, t, t.HeadSHA)
}

func readChecksAt(ctx context.Context, requests *probe, repoPath string, t Target, sha string) ([]checkRun, int, string, string) {
	commitPath := repoPath + "/commits/" + sha
	var suites struct {
		Total *int `json:"total_count"`
	}
	// GitHub caps commit-level check runs at the latest 1,000 check suites.
	// Refuse that boundary rather than reporting uniqueness or absence.
	if _, why := requests.get(ctx, commitPath+"/check-suites?per_page=1", &suites); why != "" {
		return nil, 0, "unconfirmed", why
	}
	if suites.Total == nil || *suites.Total < 0 {
		return nil, 0, "unconfirmed", "suite_count_unconfirmed"
	}
	if *suites.Total >= maxSuites {
		return nil, 0, "unsupported", "suite_count_exceeds_bound"
	}
	return readChecks(ctx, requests, commitPath, t)
}

func readChecks(ctx context.Context, p *probe, commitPath string, target Target) ([]checkRun, int, string, string) {
	q := url.Values{
		"filter": {"all"}, "per_page": {strconv.Itoa(pageSize)}, "check_name": {target.CheckName},
		"app_id": {strconv.FormatUint(target.CheckAppID, 10)},
	}
	seen := make(map[uint64]bool)
	var candidates []checkRun
	total := -1
	for page := 1; page <= maxPages; page++ {
		q.Set("page", strconv.Itoa(page))
		var body struct {
			Total *int        `json:"total_count"`
			Runs  *[]checkRun `json:"check_runs"`
		}
		header, why := p.get(ctx, commitPath+"/check-runs?"+q.Encode(), &body)
		if why != "" {
			return nil, page, "unconfirmed", why
		}
		if body.Total == nil || body.Runs == nil || *body.Total < 0 || (total >= 0 && total != *body.Total) ||
			len(*body.Runs) > pageSize {
			return nil, page, "unconfirmed", "inconsistent_check_pages"
		}
		total = *body.Total
		if total > maxPages*pageSize {
			return nil, page, "unsupported", "check_pagination_limit"
		}
		for _, run := range *body.Runs {
			if run.ID == 0 || seen[run.ID] {
				return nil, page, "unconfirmed", "inconsistent_check_pages"
			}
			seen[run.ID] = true
			if run.Name == target.CheckName && run.App.ID == target.CheckAppID {
				candidates = append(candidates, run)
			}
		}
		more := nextLink.MatchString(strings.Join(header.Values("Link"), ","))
		if len(seen) > total || more != (len(seen) < total) || (more && len(*body.Runs) == 0) {
			return nil, page, "unconfirmed", "inconsistent_check_pages"
		}
		if !more {
			return candidates, page, "", ""
		}
	}
	return nil, maxPages, "unsupported", "check_pagination_limit"
}

func evaluateCheck(t Target, r checkRun, now time.Time) (*Check, string, string) {
	return evaluateCheckAt(t, r, t.HeadSHA, now)
}

func evaluateCheckAt(t Target, r checkRun, expectedSHA string, now time.Time) (*Check, string, string) {
	if r.HeadSHA != expectedSHA {
		return nil, "unconfirmed", "check_head_not_exact"
	}
	associations := 0
	for _, pr := range r.PullRequests {
		if pr.ID != t.DraftID && pr.Number != t.DraftNumber {
			continue
		}
		if t.matchPull(pr, false) != "" {
			return nil, "blocked", "check_draft_identity_changed"
		}
		associations++
	}
	if associations != 1 {
		return nil, "unconfirmed", "check_draft_attribution_unconfirmed"
	}
	return evaluateCheckRun(r, t.Deadline, now)
}

func evaluateCheckRun(r checkRun, deadline, now time.Time) (*Check, string, string) {
	check := &Check{ID: r.ID, Name: r.Name, AppID: r.App.ID, HeadSHA: r.HeadSHA,
		Status: r.Status, Conclusion: r.Conclusion, CompletedAt: r.CompletedAt}
	switch r.Status {
	case "queued", "in_progress", "pending", "waiting", "requested":
		if r.CompletedAt != nil || r.Conclusion != "" {
			return nil, "unconfirmed", "inconsistent_check_status"
		}
		if !now.Before(deadline) {
			return check, "timed_out", "deadline_with_unfinished_check"
		}
		return check, "pending", "check_not_completed"
	case "completed":
		if r.CompletedAt == nil || r.CompletedAt.IsZero() || r.CompletedAt.After(now) {
			return nil, "unconfirmed", "check_completion_unconfirmed"
		}
		if r.CompletedAt.After(deadline) {
			return check, "timed_out", "check_completed_after_deadline"
		}
		switch r.Conclusion {
		case "success":
			return check, "check_succeeded", "matching_check_completed"
		case "action_required":
			return check, "action_required", "github_reports_action_required"
		case "timed_out":
			return check, "timed_out", "github_reports_check_timeout"
		case "failure", "cancelled", "stale", "startup_failure":
			return check, "check_failed", "matching_check_concluded_unsuccessfully"
		case "neutral", "skipped":
			return check, "inconclusive", "check_reported_no_success"
		}
	}
	return nil, "unsupported", "unknown_check_status_or_conclusion"
}
