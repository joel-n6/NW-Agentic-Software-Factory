package github

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// AcceptedRepair carries the scope of a verified observer statement.
// Never infer this scope from a filename or a GitHub comment.
type AcceptedRepair struct {
	// Derives the expected external IDs from the same policy and acceptance
	// as the service. This is a digest calculation, never a signing callback.
	StatementFor        func(string) (string, error) `json:"-"`
	Task, Report, Epoch string
	IssuedAt, ExpiresAt time.Time
	Publisher           AppInstallationTarget
	Check               contracts.ReviewCheck
}

func acceptedPercentFile(dir string, count int, files []delegatedFile) bool {
	if dir != "docs/trials" || count != 1 || len(files) != 1 {
		return false
	}
	f := files[0]
	return f.Name == contracts.RepairTrialFile && f.Status == "modified" && f.Previous == "" && f.Patch != "" && f.Changes > 0 && f.Changes <= 100
}

func reviewNow(p *probe) time.Time {
	if p.now != nil {
		return p.now().UTC()
	}
	return time.Now().UTC()
}

func (t DelegatedTarget) confirmAcceptedRepair(ctx context.Context, p *probe) error {
	a := t.Repair
	if a.StatementFor == nil || a.Publisher.AppID == 0 || a.Publisher.AppID == t.Profiles.Code.AppID || a.Publisher.AppID == t.Profiles.Security.AppID || !RequiredTrialCI(a.Check) || !contracts.IsDigest(a.Report) || contracts.ValidateEpoch(a.Epoch, a.IssuedAt, a.ExpiresAt, reviewNow(p)) != nil {
		return hostedHold("repair review grant unavailable")
	}
	report, err := acceptRepairTrial(ctx, p, t, a.Task)
	if err != nil {
		return err
	}
	if report != a.Report {
		return hostedHold("repair differs from independent acceptance")
	}
	return nil
}

// Recheck readiness and CI without allowing the service's own publications
// to change the proof for the remaining roles. The final gate separately
// verifies the exact service disposition for each of the three checks.
func (t DelegatedTarget) confirmRepairReviews(p *probe, events []readyEvent, runs []checkRun, proof string) error {
	a := t.Repair
	now := reviewNow(p)
	if contracts.ValidateEpoch(a.Epoch, a.IssuedAt, a.ExpiresAt, now) != nil {
		return hostedHold("repair review expired")
	}
	first := ""
	for _, event := range events {
		if event.Event == "committed" {
			first = event.SHA
			break
		}
	}
	publisher := TrialPublisher{Target: t, Installation: a.Publisher}
	if _, err := publisher.readyHistory(events, first, TrialWriteIntent{}, a.IssuedAt, now); err != nil {
		return err
	}
	digest, err := a.StatementFor(proof)
	if err != nil || !contracts.IsDigest(digest) {
		return hostedHold("unbound repair decision")
	}
	roles := [3]string{"code", "security", "policy"}
	checks := delegatedChecks(t.Profiles)
	seen := map[string]bool{}
	ids := map[uint64]bool{}
	var ci []checkRun
	for _, r := range runs {
		if ids[r.ID] {
			return hostedHold("duplicate check identity")
		}
		ids[r.ID] = true
		service := false
		for i, c := range checks[4:] {
			if r.Name != c.Name {
				continue
			}
			if r.ExternalID != "nwaf-review-"+roles[i]+"-"+digest || seen[c.Name] || r.ID == 0 || r.App.ID != c.AppID || r.HeadSHA != t.Pull.Head || r.Status != "completed" || r.Conclusion != "success" || r.CompletedAt == nil || r.CompletedAt.Before(a.IssuedAt.Truncate(time.Second)) || r.CompletedAt.After(now) {
				return hostedHold("conflicting service check")
			}
			seen[c.Name] = true
			service = true
		}
		if !service {
			ci = append(ci, r)
		}
	}
	target := Target{DraftID: t.Pull.PullID, DraftNumber: t.Pull.PullNumber, RepositoryID: t.Repository.ID, HeadRepositoryID: t.Repository.ID, BaseBranch: t.Branch, HeadBranch: trialBranch(t.Issue), BaseSHA: t.Pull.Base, HeadSHA: t.Pull.Head}
	failed, _, err := draftInventory(t, target, a.Check, ci, a.IssuedAt.Truncate(time.Second), now)
	if err != nil || failed.ID != 0 {
		return hostedHold("repair CI no longer confirms the accepted PR")
	}
	return nil
}
