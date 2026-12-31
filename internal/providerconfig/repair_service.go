package providerconfig

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// RepairServiceRequest is sent privately over stdin. The service reconstructs
// the statement and checks the original draft and failure independently.
type RepairServiceRequest struct {
	Enrollment contracts.Enrollment         `json:"enrollment"`
	Manifest   contracts.Manifest           `json:"manifest"`
	Original   contracts.Admission          `json:"original"`
	Pull       contracts.ReviewPullIdentity `json:"pull"`
	Decision   contracts.DraftRepair        `json:"decision"`
}

func (r RepairServiceRequest) Validate(now time.Time) error {
	d := r.Decision
	if now.Before(d.AuthorizedAt) || !now.Before(d.Deadline) || r.Manifest.Validate(r.Enrollment, now.UTC()) != nil {
		return ErrDenied
	}
	a := r.Original
	in := contracts.FixtureInput{Enrollment: r.Enrollment, Manifest: r.Manifest, RequestDigest: a.RequestDigest}
	if a.Process != nil || a.Reason != "" || a.Delivery == nil || a.Delivery.CancellationRequested || a.Delivery.Validate(in, a.Run) != nil {
		return ErrDenied
	}
	want, err := contracts.PrepareServiceRepair(r.Enrollment, r.Manifest, r.Original, r.Pull, d.Feedback.PublicationSHA256, d.Feedback, d.Correction, d.AuthorizedAt)
	if err != nil || d != want {
		return ErrDenied
	}
	return nil
}

func (r RepairServiceRequest) draft(p ReleasePolicy) (github.TrialWriteIntent, string, error) {
	e, d := r.Enrollment, r.Decision
	pin, err := contracts.Digest(e)
	if err != nil {
		return github.TrialWriteIntent{}, "", err
	}
	marker := github.RepairHandoffMarker(pin, d.HandoffEvidenceSHA256)
	grant := e.Delivery.RepairGrant
	pub := github.TrialPublisher{Target: github.DelegatedTarget{Repository: grant.Repository, Issue: grant.Issue, Criteria: grant.CriteriaSHA256, Pull: r.Pull}, Installation: p.Delegation.Trial.Publisher}
	scope := pub.WriteScope()
	body, err := github.RepairDraftBody(scope, marker)
	if err != nil {
		return github.TrialWriteIntent{}, "", err
	}
	return github.TrialWriteIntent{TrialWriteScope: scope, Operation: "draft", Head: r.Pull.Head, RequestSHA256: contracts.SHA256(body)}, marker, nil
}

// AuthorizeServiceRepair never publishes a branch, review check or PR.
// The signer is reached only under the exact editor-approved revision.
func AuthorizeServiceRepair(ctx context.Context, directory string, r RepairServiceRequest, reviewer github.AppInstallationTarget, keyPin string, sign func(contracts.LocalReviewAuthority, []byte) ([]byte, error)) (string, error) {
	return authorizeServiceRepair(ctx, directory, r, reviewer, keyPin, sign, time.Now, func(intent github.TrialWriteIntent, marker string) (contracts.ReviewPullIdentity, contracts.DraftRepairFeedback, error) {
		e := r.Enrollment
		pull, err := RecoverRepairDraft(ctx, directory, e, intent, marker, e.IssuedAt)
		if err != nil || pull != r.Pull {
			return pull, contracts.DraftRepairFeedback{}, err
		}
		feedback, err := ObserveRepairFailure(ctx, directory, e, pull, r.Decision.Feedback.PublicationSHA256)
		return pull, feedback, err
	})
}

func authorizeServiceRepair(ctx context.Context, directory string, r RepairServiceRequest, reviewer github.AppInstallationTarget, keyPin string, sign func(contracts.LocalReviewAuthority, []byte) ([]byte, error), clock func() time.Time, observe func(github.TrialWriteIntent, string) (contracts.ReviewPullIdentity, contracts.DraftRepairFeedback, error)) (string, error) {
	e, d := r.Enrollment, r.Decision
	if sign == nil || ctx.Err() != nil || r.Validate(clock()) != nil {
		return "", ErrDenied
	}
	snapshot, err := Load(directory)
	if err != nil {
		return "", err
	}
	policy, err := snapshot.repairPolicy(e)
	if err != nil {
		return "", err
	}
	trial := policy.Delegation.Trial
	if trial.Base != e.BaseRevision || trial.Signing.Reviewer != reviewer || trial.Signing.ReviewerKey != keyPin {
		return "", ErrDenied
	}
	intent, marker, err := r.draft(policy)
	if err != nil {
		return "", err
	}
	pull, feedback, err := observe(intent, marker)
	if err != nil {
		return "", err
	}
	if pull != r.Pull || feedback != d.Feedback {
		return "", ErrConflict
	}
	var result string
	err = guardSettingsRevision(ctx, directory, snapshot.Revision, func(root *os.Root) error {
		if r.Validate(clock()) != nil {
			return ErrDenied
		}
		raw, err := d.ServiceSigningBytes(e)
		if err != nil {
			return err
		}
		// An independent service-side claim also covers direct helper invocations.
		// A lost reply never allows a different run or a longer signing window.
		name := fmt.Sprintf("repair-signing-%d-%d.sha256", policy.GitHub.ID, trial.Issue)
		if err := claimRepairSigning(root, name, raw); err != nil {
			return err
		}
		if ctx.Err() != nil || r.Validate(clock()) != nil {
			return ErrDenied
		}
		sig, err := sign(policy.Delegation.Service, raw)
		if err != nil {
			return err
		}
		d.Service.Signature = base64.StdEncoding.EncodeToString(sig)
		if ctx.Err() != nil || r.Validate(clock()) != nil || d.ValidateInput(e, r.Manifest, r.Original.RequestDigest) != nil {
			return ErrDenied
		}
		result = d.Service.Signature
		return nil
	})
	if err != nil {
		return "", err
	}
	return result, nil
}

func claimRepairSigning(root *os.Root, name string, raw []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(contracts.SHA256(raw) + "\n")
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
