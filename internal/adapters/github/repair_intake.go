package github

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// CheckRepairIntake verifies the isolated percentage task through the
// independent reader. It never reserves a run or authorizes publication.
func CheckRepairIntake(ctx context.Context, t DelegatedTarget, e contracts.Enrollment, m contracts.Manifest) error {
	return checkRepairIntake(ctx, t, e, m, time.Now)
}

func checkRepairIntake(ctx context.Context, t DelegatedTarget, e contracts.Enrollment, m contracts.Manifest, now func() time.Time) error {
	return checkRepairTask(ctx, t, e, m, now, true)
}

// CheckRepairHandoffIssue verifies the same enrolled task and protected base
// for a local handoff. The target identifies the base only. A corrected
// handoff must separately establish its reserved draft and failed check.
func CheckRepairHandoffIssue(ctx context.Context, t DelegatedTarget, e contracts.Enrollment, m contracts.Manifest) error {
	return checkRepairTask(ctx, t, e, m, time.Now, false)
}

func checkRepairTask(ctx context.Context, t DelegatedTarget, e contracts.Enrollment, m contracts.Manifest, now func() time.Time, beforePublication bool) error {
	root := "/repos/" + t.Repository.Owner + "/" + t.Repository.Name
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if ctx.Err() != nil || !ok || reader.service == nil || reader.root != root ||
		m.Validate(e, now().UTC()) != nil || e.Delivery == nil || e.Delivery.FundedPublicTask ||
		t.Pull != (contracts.ReviewPullIdentity{Scope: e.Scope, Base: e.BaseRevision}) || !revision.MatchString(e.BaseRevision) ||
		t.Repair != nil || t.Branch != TrialBase || t.Directory != "docs/trials" || t.Strategy != "merge" ||
		t.Submitter.Validate() != nil || t.PublisherBotID == 0 || t.PublisherBotID == t.Submitter.ID {
		return hostedHold("independent repair intake unavailable")
	}
	g := e.Delivery.RepairGrant
	task, _, err := contracts.RepairTrialInputs()
	pin, digestErr := contracts.Digest(task)
	if err != nil || digestErr != nil || e.Delivery.File != task.File || e.Delivery.TaskSHA256 != pin ||
		(!beforePublication && g.LocalHandoff == (contracts.LocalHandoffOptIn{})) ||
		g.Validate() != nil || g.Repository != t.Repository || g.Issue != t.Issue || g.CriteriaSHA256 != t.Criteria || !RequiredTrialCI(g.Check) {
		return hostedHold("repair intake differs from the enrolled task")
	}
	p := &probe{origin: apiOrigin}
	if err := confirmRepairIssue(ctx, p, t, task); err != nil {
		return err
	}
	tree, err := trialTree(ctx, p, root, e.BaseRevision)
	entry := tree[task.File]
	if err != nil || entry.Type != "blob" || entry.Mode != "100644" {
		return hostedHold("regular repair fixture missing at the enrolled base")
	}
	before, blob, err := trialBlob(ctx, p, root, task.File, e.BaseRevision)
	if err != nil || entry.SHA != blob || before != contracts.RepairTrialBase {
		return hostedHold("repair preimage differs from the enrolled task")
	}
	if beforePublication {
		if err := confirmRepairDestination(ctx, p, t, g.Check); err != nil {
			return err
		}
		if !unusedRepairBranch(ctx, p, root, t.Issue) {
			return hostedHold("unused repair branch unconfirmed")
		}
	} else if err := confirmReviewBase(ctx, p, t.Repository, t.Branch, t.Strategy, t.Pull); err != nil {
		return err
	}
	// A changed issue or expired grant cannot survive the independent reads.
	if err := confirmRepairIssue(ctx, p, t, task); err != nil {
		return err
	}
	if ctx.Err() != nil || m.Validate(e, now().UTC()) != nil {
		return hostedHold("repair intake window ended")
	}
	return nil
}

// ValidRepairHandoffSource checks the fixture's exact preimage and the
// bounded percentage expression without importing or executing the source.
func ValidRepairHandoffSource(before, after string) bool {
	return before == contracts.RepairTrialBase && clampModule.MatchString(after)
}

// Repeat these checks at the write boundary. The intake read is not a lease.
func confirmRepairDestination(ctx context.Context, p *probe, a DelegatedTarget, check contracts.ReviewCheck) error {
	if err := confirmReviewBase(ctx, p, a.Repository, a.Branch, a.Strategy, a.Pull); err != nil {
		return err
	}
	root := "/repos/" + a.Repository.Owner + "/" + a.Repository.Name
	rules, err := stagedBranchRules[mergeProtectionRule](ctx, p, root, TrialBase)
	if err != nil || !delegatedRules(rules, a.Profiles) || !RequiredTrialCI(check) {
		return hostedHold("repair protections or producer changed")
	}
	return checkUnusedDraftHead(ctx, p, root, Target{Owner: a.Repository.Owner, HeadBranch: trialBranch(a.Issue)})
}
