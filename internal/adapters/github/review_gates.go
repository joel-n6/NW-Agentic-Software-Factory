package github

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ReviewGateTarget pins the exact change and the two independently interpreted
// check producers. It is supplied by the operator, never inferred from a comment.
type ReviewGateTarget struct {
	SchemaVersion int         `json:"schema_version"`
	Pull          Target      `json:"pull"`
	Code          ReviewCheck `json:"code"`
	Security      ReviewCheck `json:"security"`
}

type ReviewCheck = contracts.ReviewCheck

type ReviewGateResult struct {
	Expected ReviewCheck `json:"expected"`
	State    string      `json:"state"`
	Reason   string      `json:"reason"`
	Check    *Check      `json:"check,omitempty"`
	Evidence string      `json:"evidence,omitempty"`
}

type ReviewGateReport struct {
	SchemaVersion  int              `json:"schema_version"`
	Scope          contracts.Scope  `json:"scope"`
	RepositoryID   uint64           `json:"repository_id,string"`
	PullID         uint64           `json:"pull_id,string"`
	PullNumber     uint64           `json:"pull_number,string"`
	BaseSHA        string           `json:"base_sha,omitempty"`
	IntegrationSHA string           `json:"integration_sha,omitempty"`
	HeadSHA        string           `json:"head_sha"`
	ObservedAt     time.Time        `json:"observed_at"`
	State          string           `json:"state"`
	Reason         string           `json:"reason,omitempty"`
	Code           ReviewGateResult `json:"code"`
	Security       ReviewGateResult `json:"security"`
}

func (t ReviewGateTarget) validate(e contracts.Enrollment) error {
	pins := contracts.ReviewProfiles{Code: t.Code, Security: t.Security}
	if t.SchemaVersion != contracts.Version || pins.Validate() != nil ||
		t.Pull.CheckName != "" || t.Pull.CheckAppID != 0 {
		return contracts.Reject(contracts.CodeInvalid, "supply two distinct, trusted review check identities")
	}
	first := t.Pull
	first.CheckName, first.CheckAppID = t.Code.Name, t.Code.AppID
	return first.validate(e)
}

// ObserveReviewGates reads the public Checks API only. Its report is evidence
// for the operator and grants no permission to merge or publish.
func ObserveReviewGates(ctx context.Context, e contracts.Enrollment, t ReviewGateTarget) (ReviewGateReport, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	p := &probe{client: client, origin: apiOrigin}
	return observeReviewGates(ctx, e, t, p, time.Now)
}

func observeReviewGates(ctx context.Context, e contracts.Enrollment, t ReviewGateTarget, p *probe, now func() time.Time) (out ReviewGateReport, err error) {
	if err := t.validate(e); err != nil {
		return out, err
	}
	pr := t.Pull
	out = ReviewGateReport{SchemaVersion: contracts.Version, Scope: pr.Scope, RepositoryID: pr.RepositoryID,
		PullID: pr.DraftID, PullNumber: pr.DraftNumber, BaseSHA: pr.BaseSHA, HeadSHA: pr.HeadSHA,
		State: "hold", Code: ReviewGateResult{Expected: t.Code}, Security: ReviewGateResult{Expected: t.Security}}
	defer func() { out.ObservedAt = now().UTC() }()
	hold := func(reason string) {
		out.Reason = reason
		out.Code = ReviewGateResult{Expected: t.Code, State: "unconfirmed", Reason: reason}
		out.Security = ReviewGateResult{Expected: t.Security, State: "unconfirmed", Reason: reason}
	}
	if pr.HeadRepositoryID != pr.RepositoryID {
		hold("fork_head")
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	repoPath := "/repos/" + pr.Owner + "/" + pr.Repository
	prPath := repoPath + "/pulls/" + strconv.FormatUint(pr.DraftNumber, 10)
	var repo repository
	if _, why := p.get(ctx, repoPath, &repo); why != "" {
		hold(why)
		return out, nil
	}
	if repo.ID != pr.RepositoryID || !strings.EqualFold(repo.FullName, pr.Owner+"/"+pr.Repository) {
		hold("repository_identity_unconfirmed")
		return out, nil
	}
	readPull := func() string {
		var observed pull
		if _, why := p.get(ctx, prPath, &observed); why != "" {
			return why
		}
		if observed.State != "open" || observed.Merged == nil || *observed.Merged {
			return "pull_request_not_open"
		}
		return pr.matchPull(observed, false)
	}
	if why := readPull(); why != "" {
		hold(why)
		return out, nil
	}
	out.readChecks(func(expected ReviewCheck) ReviewGateResult {
		return checkReviewGate(ctx, p, repoPath, pr, expected, func(run checkRun) (*Check, string, string) {
			return evaluateCheck(pr, run, now())
		})
	})
	if why := readPull(); why != "" {
		hold(why)
		return out, nil
	}
	if out.Code.State == "check_succeeded" && out.Security.State == "check_succeeded" {
		out.State = "reviews_passed"
	} else {
		out.Reason = "both_reviews_required"
	}
	return out, nil
}

func (out *ReviewGateReport) readChecks(read func(ReviewCheck) ReviewGateResult) {
	out.Code, out.Security = read(out.Code.Expected), read(out.Security.Expected)
	if out.Code.State != "check_succeeded" || out.Security.State != "check_succeeded" {
		return
	}
	// Check again before reporting a pass in case a reviewer reran on
	// the same commit while the other result was being read.
	for _, result := range []*ReviewGateResult{&out.Code, &out.Security} {
		current := read(result.Expected)
		if current.State != "check_succeeded" || current.Check.ID != result.Check.ID ||
			!current.Check.CompletedAt.Equal(*result.Check.CompletedAt) {
			*result = ReviewGateResult{Expected: result.Expected, State: "unconfirmed", Reason: "review_check_changed"}
		}
	}
}

func checkReviewGate(ctx context.Context, p *probe, repoPath string, target Target, expected ReviewCheck,
	evaluate func(checkRun) (*Check, string, string)) ReviewGateResult {
	out := ReviewGateResult{Expected: expected}
	target.CheckAppID, target.CheckName = expected.AppID, expected.Name
	runs, _, state, reason := readDraftChecks(ctx, p, repoPath, target)
	switch {
	case reason != "":
		out.State, out.Reason = state, reason
	case len(runs) == 0:
		out.State, out.Reason = "missing", "review_check_missing"
	case len(runs) > 1:
		out.State, out.Reason = "ambiguous", "multiple_runs_for_review_check"
	default:
		out.Check, out.State, out.Reason = evaluate(runs[0])
		if out.Check != nil {
			out.Evidence = fmt.Sprintf("https://github.com/%s/%s/runs/%d", target.Owner, target.Repository, out.Check.ID)
		}
	}
	return out
}
