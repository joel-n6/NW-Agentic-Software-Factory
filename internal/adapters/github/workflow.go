package github

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// WorkflowRunTarget identifies the workflow event and exact attempt reviewed
// by the operator. The expected job/check name and producer come from Target.
type WorkflowRunTarget struct {
	WorkflowID   uint64 `json:"workflow_id,string"`
	WorkflowPath string `json:"workflow_path"`
	Event        string `json:"event"`
	RunID        uint64 `json:"run_id,string"`
	Attempt      uint64 `json:"run_attempt"`
	RunnerLabel  string `json:"runner_label"`
}

// WorkflowObservation joins public Actions and Checks API records. It is
// evidence of a recorded execution, not of effective permissions or CI safety.
type WorkflowObservation struct {
	SchemaVersion int                  `json:"schema_version"`
	Target        Target               `json:"target"`
	Workflow      WorkflowRunTarget    `json:"workflow"`
	State         string               `json:"state"`
	Reason        string               `json:"reason"`
	ObservedAt    time.Time            `json:"observed_at"`
	RetryAt       time.Time            `json:"retry_at,omitzero"`
	APIRequests   int                  `json:"api_requests"`
	JobPages      int                  `json:"job_pages"`
	Run           *ObservedWorkflowRun `json:"run,omitempty"`
	Job           *ObservedWorkflowJob `json:"job,omitempty"`
	Check         *Check               `json:"check,omitempty"`
}

type ObservedWorkflowRun struct {
	HeadSHA      string `json:"head_sha"`
	CheckSuiteID uint64 `json:"check_suite_id,string"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion,omitempty"`
}

type ObservedWorkflowJob struct {
	ID              uint64     `json:"id,string"`
	Name            string     `json:"name"`
	RunnerID        uint64     `json:"runner_id,string,omitzero"`
	RunnerName      string     `json:"runner_name,omitempty"`
	RunnerGroupName string     `json:"runner_group_name,omitempty"`
	RunnerGroupID   *uint64    `json:"runner_group_id,omitempty"`
	RunnerLabel     string     `json:"runner_label,omitempty"`
	Status          string     `json:"status"`
	Conclusion      string     `json:"conclusion,omitempty"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
}

type actionsRun struct {
	ID             uint64     `json:"id"`
	WorkflowID     uint64     `json:"workflow_id"`
	CheckSuiteID   uint64     `json:"check_suite_id"`
	Path           string     `json:"path"`
	Event          string     `json:"event"`
	Attempt        uint64     `json:"run_attempt"`
	HeadBranch     string     `json:"head_branch"`
	HeadSHA        string     `json:"head_sha"`
	Status         string     `json:"status"`
	Conclusion     string     `json:"conclusion"`
	Repository     repository `json:"repository"`
	HeadRepository repository `json:"head_repository"`
	PullRequests   []pull     `json:"pull_requests"`
}

func (r actionsRun) observation() ObservedWorkflowRun {
	return ObservedWorkflowRun{HeadSHA: r.HeadSHA, CheckSuiteID: r.CheckSuiteID, Status: r.Status, Conclusion: r.Conclusion}
}

type actionsCheck struct {
	checkRun
	Suite struct {
		ID uint64 `json:"id"`
	} `json:"check_suite"`
}

type actionsJob struct {
	ID              uint64     `json:"id"`
	Name            string     `json:"name"`
	RunID           uint64     `json:"run_id"`
	Attempt         uint64     `json:"run_attempt"`
	HeadBranch      string     `json:"head_branch"`
	HeadSHA         string     `json:"head_sha"`
	CheckURL        string     `json:"check_run_url"`
	RunnerID        uint64     `json:"runner_id"`
	RunnerName      string     `json:"runner_name"`
	RunnerGroupID   *uint64    `json:"runner_group_id"`
	RunnerGroupName string     `json:"runner_group_name"`
	Labels          []string   `json:"labels"`
	Status          string     `json:"status"`
	Conclusion      string     `json:"conclusion"`
	CompletedAt     *time.Time `json:"completed_at"`
}

func (w WorkflowRunTarget) validate(e contracts.Enrollment, t Target) error {
	path, underWorkflows := strings.CutPrefix(w.WorkflowPath, ".github/workflows/")
	if !underWorkflows || !refPart.MatchString(path) || strings.Contains(path, "..") ||
		(!strings.HasSuffix(path, ".yml") && !strings.HasSuffix(path, ".yaml")) ||
		w.WorkflowID == 0 || w.RunID == 0 || w.Attempt == 0 || !refPart.MatchString(w.RunnerLabel) {
		return contracts.Reject(contracts.CodeInvalid, "workflow observation requires an exact workflow path, IDs, attempt and runner label")
	}
	switch w.Event {
	case "push":
		return t.validateTarget(e)
	case "pull_request":
		return t.validate(e)
	default:
		return contracts.Reject(contracts.CodeInvalid, "workflow observation requires a push or pull_request event")
	}
}

// ObserveWorkflow uses anonymous fixed-origin GETs against public GitHub.
func ObserveWorkflow(ctx context.Context, e contracts.Enrollment, t Target, w WorkflowRunTarget) (WorkflowObservation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeWorkflow(ctx, e, t, w, client, apiOrigin, time.Now)
}

func observeWorkflow(ctx context.Context, e contracts.Enrollment, t Target, w WorkflowRunTarget, client *http.Client, origin string, now func() time.Time) (out WorkflowObservation, err error) {
	if err := w.validate(e, t); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	p := probe{client: client, origin: origin, now: now}
	out = WorkflowObservation{SchemaVersion: contracts.Version, Target: t, Workflow: w}
	defer func() {
		out.ObservedAt, out.APIRequests = now().UTC(), p.count
		out.RetryAt = p.retryAt(out.ObservedAt)
	}()
	result := func(state, reason string) (WorkflowObservation, error) {
		out.State, out.Reason = state, reason
		return out, nil
	}
	if t.RepositoryID != t.HeadRepositoryID {
		return result("unsupported", "fork_head")
	}

	fullName := t.Owner + "/" + t.Repository
	repoPath := "/repos/" + fullName
	var repo repository
	if _, why := p.get(ctx, repoPath, &repo); why != "" {
		return result("unconfirmed", why)
	}
	if repo.ID == 0 || repo.FullName == "" {
		return result("unconfirmed", "repository_identity_unconfirmed")
	}
	if !matchesActionsRepository(repo, t.RepositoryID, fullName) {
		return result("blocked", "repository_identity_changed")
	}
	// The repository response supplies the canonical spelling for generated
	// check URLs. The pinned name and numeric ID still constrain the path.
	repoPath = "/repos/" + repo.FullName
	runPath := repoPath + "/actions/runs/" + strconv.FormatUint(w.RunID, 10)
	var run actionsRun
	if _, why := p.get(ctx, runPath, &run); why != "" {
		return result("unconfirmed", why)
	}
	if why := matchActionsRun(run, t, w, fullName); why != "" {
		return result("blocked", why)
	}
	prPath := repoPath + "/pulls/" + strconv.FormatUint(t.DraftNumber, 10)
	if w.Event == "pull_request" {
		if why := confirmWorkflowPull(ctx, &p, prPath, t, run.HeadSHA); why != "" {
			return result("unconfirmed", why)
		}
	}

	jobsPath := runPath + "/attempts/" + strconv.FormatUint(w.Attempt, 10) + "/jobs"
	job, pages, state, why := readActionsJob(ctx, &p, jobsPath, t.CheckName)
	out.JobPages = pages
	if why != "" {
		return result(state, why)
	}
	if job != nil && (job.RunID != w.RunID || job.Attempt != w.Attempt || job.HeadBranch != t.HeadBranch || job.HeadSHA != run.HeadSHA) {
		return result("blocked", "job_identity_changed")
	}
	var check *checkRun
	if job != nil && job.CheckURL != "" {
		id, ok := actionsCheckID(job.CheckURL, repoPath)
		if !ok {
			return result("blocked", "job_check_url_not_exact")
		}
		var response actionsCheck
		if _, why := p.get(ctx, repoPath+"/check-runs/"+strconv.FormatUint(id, 10), &response); why != "" {
			return result("unconfirmed", why)
		}
		check = &response.checkRun
		if check.ID != id || check.Name != t.CheckName || check.App.ID != t.CheckAppID ||
			check.HeadSHA != run.HeadSHA || response.Suite.ID != run.CheckSuiteID {
			return result("blocked", "check_identity_changed")
		}
		if w.Event == "pull_request" && !matchesWorkflowPull(check.PullRequests, t) {
			return result("blocked", "check_pull_request_not_exact")
		}
	}

	var latest actionsRun
	if _, why := p.get(ctx, runPath, &latest); why != "" {
		return result("unconfirmed", why)
	}
	if reason := matchActionsRun(latest, t, w, fullName); reason != "" {
		return result("blocked", reason)
	}
	if latest.observation() != run.observation() {
		return result("unconfirmed", "workflow_run_changed_during_read")
	}
	if w.Event == "pull_request" {
		if why := confirmWorkflowPull(ctx, &p, prPath, t, run.HeadSHA); why != "" {
			return result("unconfirmed", why)
		}
	}
	return classifyWorkflowObservation(out, run.observation(), job, check, now()), nil
}

func matchesActionsRepository(repo repository, id uint64, fullName string) bool {
	return repo.ID == id && len(repo.FullName) == len(fullName) && strings.EqualFold(repo.FullName, fullName)
}

func matchActionsRun(run actionsRun, t Target, w WorkflowRunTarget, fullName string) string {
	switch {
	case run.ID != w.RunID || run.WorkflowID != w.WorkflowID || run.Path != w.WorkflowPath || run.CheckSuiteID == 0 ||
		run.Event != w.Event || run.HeadBranch != t.HeadBranch ||
		!matchesActionsRepository(run.Repository, t.RepositoryID, fullName) ||
		!matchesActionsRepository(run.HeadRepository, t.HeadRepositoryID, fullName):
		return "workflow_run_identity_changed"
	case run.Attempt != w.Attempt:
		return "workflow_run_attempt_changed"
	case !revision.MatchString(run.HeadSHA) || len(run.HeadSHA) != len(t.HeadSHA) || (w.Event == "push" && run.HeadSHA != t.HeadSHA):
		return "workflow_run_head_not_exact"
	case w.Event == "pull_request" && !matchesWorkflowPull(run.PullRequests, t):
		return "workflow_run_pull_request_not_exact"
	}
	return ""
}

func matchesWorkflowPull(associations []pull, t Target) bool {
	return len(associations) == 1 && t.matchPull(associations[0], false) == ""
}

// The run and check associations alone are not a current view of the PR.
// A generated merge head needs the additional match to GitHub's merge SHA.
func confirmWorkflowPull(ctx context.Context, p *probe, path string, t Target, runHead string) string {
	var pr struct {
		pull
		MergeCommitSHA string `json:"merge_commit_sha"`
	}
	if _, why := p.get(ctx, path, &pr); why != "" {
		return why
	}
	if pr.State != "open" || pr.Merged == nil || *pr.Merged || t.matchPull(pr.pull, false) != "" {
		return "workflow_pull_request_not_current"
	}
	if runHead != t.HeadSHA && pr.MergeCommitSHA != runHead {
		return "pull_request_merge_head_not_exact"
	}
	return ""
}

func actionsCheckID(link, repoPath string) (uint64, bool) {
	id, found := strings.CutPrefix(link, apiOrigin+repoPath+"/check-runs/")
	n, err := strconv.ParseUint(id, 10, 64)
	return n, found && err == nil && n > 0 && id == strconv.FormatUint(n, 10)
}

func readActionsJob(ctx context.Context, p *probe, path, name string) (*actionsJob, int, string, string) {
	query := url.Values{"per_page": {strconv.Itoa(pageSize)}}
	seen := make(map[uint64]bool)
	var selected *actionsJob
	total := -1
	for page := 1; page <= maxPages; page++ {
		query.Set("page", strconv.Itoa(page))
		var data struct {
			Total *int          `json:"total_count"`
			Jobs  *[]actionsJob `json:"jobs"`
		}
		h, why := p.get(ctx, path+"?"+query.Encode(), &data)
		if why != "" {
			return nil, page, "unconfirmed", why
		}
		if data.Total == nil || data.Jobs == nil || *data.Total < 0 || (total >= 0 && total != *data.Total) ||
			len(*data.Jobs) > pageSize {
			return nil, page, "unconfirmed", "inconsistent_job_pages"
		}
		total = *data.Total
		if total > maxPages*pageSize {
			return nil, page, "unsupported", "job_pagination_limit"
		}
		for _, job := range *data.Jobs {
			if job.ID == 0 || seen[job.ID] {
				return nil, page, "unconfirmed", "inconsistent_job_pages"
			}
			seen[job.ID] = true
			if job.Name == name {
				if selected != nil {
					return nil, page, "ambiguous", "multiple_expected_jobs"
				}
				selected = &job
			}
		}
		more := nextLink.MatchString(strings.Join(h.Values("Link"), ","))
		if len(seen) > total || more != (len(seen) < total) || (more && len(*data.Jobs) == 0) {
			return nil, page, "unconfirmed", "inconsistent_job_pages"
		}
		if !more {
			return selected, page, "", ""
		}
	}
	return nil, maxPages, "unsupported", "job_pagination_limit"
}

func classifyWorkflowObservation(out WorkflowObservation, run ObservedWorkflowRun, job *actionsJob, check *checkRun, at time.Time) WorkflowObservation {
	result := func(state, reason string) WorkflowObservation {
		out.State, out.Reason = state, reason
		return out
	}
	out.Run = &run
	runState := actionsState(run.Status, run.Conclusion)
	if runState == "unconfirmed" {
		return result(runState, "inconsistent_run_status")
	}
	if job == nil || check == nil {
		switch runState {
		case "pending":
			if at.Before(out.Target.Deadline) {
				return result("pending", "expected_job_or_check_not_observed")
			}
			return result("timed_out", "deadline_without_expected_job_or_check")
		case "failed", "timed_out", "action_required", "inconclusive":
			return result(runState, "workflow_without_expected_job_or_check")
		}
		return result("unconfirmed", "completed_run_missing_job_or_check")
	}
	jobState, checkState := actionsState(job.Status, job.Conclusion), actionsState(check.Status, check.Conclusion)
	if jobState == "unconfirmed" || checkState == "unconfirmed" {
		return result("unconfirmed", "job_or_check_status_unconfirmed")
	}
	if !validActionsCompletion(job.CompletedAt, jobState, at) || !validActionsCompletion(check.CompletedAt, checkState, at) {
		return result("unconfirmed", "job_or_check_completion_unconfirmed")
	}
	out.Check = &Check{ID: check.ID, Name: check.Name, AppID: check.App.ID, HeadSHA: check.HeadSHA,
		Status: check.Status, Conclusion: check.Conclusion, CompletedAt: check.CompletedAt}
	out.Job = &ObservedWorkflowJob{ID: job.ID, Name: job.Name, Status: job.Status,
		Conclusion: job.Conclusion, CompletedAt: job.CompletedAt}
	if job.matchesRunner(out.Workflow.RunnerLabel) {
		out.Job.RunnerID, out.Job.RunnerName = job.RunnerID, job.RunnerName
		out.Job.RunnerGroupID, out.Job.RunnerGroupName = job.RunnerGroupID, job.RunnerGroupName
		out.Job.RunnerLabel = job.Labels[0]
	} else if jobState == "success" || job.RunnerID != 0 {
		// An unassigned job can be pending or skipped. A reported runner
		// still has to match, even when the job did not succeed.
		return result("blocked", "job_runner_not_exact")
	}
	if (job.CompletedAt != nil && job.CompletedAt.After(out.Target.Deadline)) ||
		(check.CompletedAt != nil && check.CompletedAt.After(out.Target.Deadline)) {
		return result("timed_out", "job_or_check_completed_after_deadline")
	}
	for _, state := range []string{"action_required", "timed_out", "failed", "pending", "inconclusive"} {
		if state == runState || state == jobState || state == checkState {
			if state == "pending" && !at.Before(out.Target.Deadline) {
				return result("timed_out", "deadline_with_unfinished_workflow")
			}
			return result(state, "workflow_job_check_"+state)
		}
	}
	return result("success", "workflow_job_check_succeeded")
}

func (job actionsJob) matchesRunner(label string) bool {
	return len(job.Labels) == 1 && job.Labels[0] == label && job.RunnerID != 0 &&
		job.RunnerGroupID != nil && *job.RunnerGroupID == 0 && job.RunnerGroupName == "GitHub Actions" &&
		len(job.RunnerName) > 0 && len(job.RunnerName) <= 128 && strings.TrimSpace(job.RunnerName) == job.RunnerName &&
		strings.IndexFunc(job.RunnerName, unicode.IsControl) < 0
}

func validActionsCompletion(completed *time.Time, state string, now time.Time) bool {
	if state == "pending" {
		return completed == nil
	}
	return completed != nil && !completed.IsZero() && !completed.After(now)
}

func actionsState(status, conclusion string) string {
	switch status {
	case "queued", "in_progress", "pending", "requested", "waiting":
		if conclusion == "" {
			return "pending"
		}
	case "completed":
		switch conclusion {
		case "success", "timed_out", "action_required":
			return conclusion
		case "failure", "cancelled", "stale", "startup_failure":
			return "failed"
		case "skipped", "neutral":
			return "inconclusive"
		}
	}
	return "unconfirmed"
}
