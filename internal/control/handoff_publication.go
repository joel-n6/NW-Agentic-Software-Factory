package control

import (
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// verifyHandoffPublication reads the decision's original publication and CI
// proof and returns the original admission time. The caller checks live GitHub
// evidence and authenticates the reserved child separately. The correction's
// deadline governs its reservation. The admitted child uses its own handoff
// window within the enrollment.
func verifyHandoffPublication(home string, e contracts.Enrollment, d contracts.DraftRepair, publisher github.AppInstallationTarget, now time.Time) (time.Time, error) {
	now = now.UTC()
	if !filepath.IsAbs(home) || e.Validate(now) != nil || e.Delivery == nil ||
		e.Delivery.RepairGrant.LocalHandoff.Mode != contracts.HandoffOriginalAndCorrected ||
		d.Validate() != nil || d.Service.Signature == "" || d.AuthorizedAt.Before(e.IssuedAt) ||
		d.AuthorizedAt.After(now) || d.Deadline.After(e.ExpiresAt) ||
		d.OriginalReview.BaseRevision != e.BaseRevision || d.OriginalReview.File != e.Delivery.File {
		return time.Time{}, errRepairJournal
	}
	if _, err := d.ServiceSigningBytes(e); err != nil {
		return time.Time{}, errRepairJournal
	}
	g := e.Delivery.RepairGrant
	f := d.Feedback
	pub := github.TrialPublisher{
		Target: github.DelegatedTarget{Repository: g.Repository, Issue: g.Issue, Criteria: g.CriteriaSHA256,
			Pull: contracts.ReviewPullIdentity{Base: e.BaseRevision}},
		Installation: publisher,
	}
	j := trialJournal{dir: filepath.Join(home, fmt.Sprintf("trial-%d-%d", g.Repository.ID, g.Issue)), scope: pub.WriteScope()}
	want, err := j.draftIntent(e, d, publisher)
	if err != nil {
		return time.Time{}, err
	}
	// Only dispatches observed by the authorization time can support the decision.
	branch, err := j.originalEvidence(e, want, d.AuthorizedAt)
	if err != nil {
		return time.Time{}, err
	}
	p, err := j.repairRecords(want, e, d.AuthorizedAt)
	if err != nil {
		return time.Time{}, err
	}
	publication, err := contracts.Digest(p)
	if err != nil || publication != f.PublicationSHA256 || p.Admission.At.After(d.AuthorizedAt) ||
		f.PullRequestID != strconv.FormatUint(p.Pull.PullID, 10) || f.PullRequestNumber != strconv.FormatUint(p.Pull.PullNumber, 10) ||
		f.BaseRevision != p.Pull.Base || f.HeadRevision != p.Pull.Head {
		return time.Time{}, errRepairJournal
	}
	ci, err := j.firstCI()
	if err != nil || ci.Pull != p.Pull || ci.PublicationSHA256 != publication || ci.Failure != f ||
		!contracts.IsDigest(ci.ChecksSHA256) || j.confirmFirstCI(ci, false) != nil {
		return time.Time{}, errRepairJournal
	}
	// Recheck the original branch proof after reading the draft and CI.
	if current, err := j.originalEvidence(e, want, d.AuthorizedAt); err != nil || current != branch {
		return time.Time{}, errRepairJournal
	}
	return p.Admission.At, nil
}
