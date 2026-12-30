package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

var errRepairJournal = errors.New("repair requires the original admitted draft and first handoff")

// The ready-PR and draft paths share intent-pull.json. An uncertain write
// consumes the same slot as a confirmed write, regardless of which path ran.
type repairDraftIntent struct {
	Publisher  github.AppInstallationTarget `json:"publisher"`
	Intent     github.TrialWriteIntent      `json:"intent"`
	Enrollment string                       `json:"enrollment_sha256"`
	Run        contracts.RunRef             `json:"original_run"`
	Handoff    string                       `json:"handoff_sha256"`
}

// Persist the observed outcome only after the publisher has finished cleanup.
// A matching remote draft alone cannot demonstrate that its token was revoked.
type repairDispatch struct {
	IntentSHA256 string                     `json:"intent_sha256"`
	App          github.AppScopeObservation `json:"app"`
}

func (d repairDispatch) confirms(want repairDraftIntent, e contracts.Enrollment, admitted, now time.Time) bool {
	pin, err := contracts.Digest(want)
	return err == nil && pin == d.IntentSHA256 && d.App.Effect == "draft" && d.App.Permission == "pull_requests:write" && d.matchesOriginalTarget(want, e, admitted, now)
}
func (d repairDispatch) matchesOriginalTarget(want repairDraftIntent, e contracts.Enrollment, admitted, now time.Time) bool {
	a, i := d.App, want.Intent
	t := a.Target
	return a.SchemaVersion == contracts.Version &&
		a.Installation == want.Publisher && a.Installation.SchemaVersion == contracts.Version && a.Installation.InstallationID != 0 && a.Installation.AccountID != 0 && a.Installation.AppID != 0 && a.Installation.AppID == i.Publisher &&
		a.State == "verified" && a.MintStatus == "issued" && a.RevocationStatus == "revoked" &&
		!a.ObservedAt.Before(admitted) && !a.ObservedAt.After(now) && a.ObservedAt.Before(t.Deadline) && a.ExpiresAt != nil && a.ObservedAt.Before(*a.ExpiresAt) &&
		t.SchemaVersion == contracts.Version && t.Scope == e.Scope && e.Delivery != nil && t.CheckName == e.Delivery.RepairGrant.Check.Name && t.CheckAppID == e.Delivery.RepairGrant.Check.AppID && t.EnrollmentSHA256 == want.Enrollment &&
		t.RepositoryID == i.Repository.ID && t.HeadRepositoryID == i.Repository.ID && t.Owner == i.Repository.Owner && t.Repository == i.Repository.Name &&
		t.BaseBranch == github.TrialBase && t.BaseSHA == i.Base && t.HeadBranch == i.Branch && t.HeadSHA == i.Head && t.DraftID == 0 && t.DraftNumber == 0
}

// recordRepairDispatch is called only after the App operation returns.
// Even if the response was lost, the dispatch must have finished cleanup
// within the original grant. Never overwrite an earlier disposition.
func (j trialJournal) recordRepairDispatch(want repairDraftIntent, e contracts.Enrollment, app github.AppScopeObservation, now time.Time) error {
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return errRepairJournal
	}
	defer root.Close()
	var publication repairPublication
	if readPrivatePlanAt("intent-pull.json", &publication.Draft, 8192, root) != nil || readPrivatePlanAt("admitted.json", &publication.Admission, 8192, root) != nil || !publication.matches(j.scope, want, e, now) {
		return errRepairJournal
	}
	pin, err := contracts.Digest(want)
	dispatch := repairDispatch{IntentSHA256: pin, App: app}
	if err != nil || !dispatch.confirms(want, e, publication.Admission.At, now) || app.Target.Deadline.After(e.ExpiresAt) {
		return errRepairJournal
	}
	return j.record("draft-dispatch", dispatch)
}

type repairPublication struct {
	DispatchSHA256 string                       `json:"dispatch_sha256"`
	Admission      trialAdmission               `json:"admission"`
	Draft          repairDraftIntent            `json:"draft"`
	Pull           contracts.ReviewPullIdentity `json:"pull"`
}

func (p repairPublication) matches(scope github.TrialWriteScope, want repairDraftIntent, e contracts.Enrollment, now time.Time) bool {
	pin, err := contracts.Digest(e)
	a := p.Admission
	return err == nil && e.Delivery != nil && pin == want.Enrollment && a.Issue == scope.Issue && a.Base == scope.Base && a.Base == e.BaseRevision &&
		a.Revision == e.Delivery.RepairGrant.SettingsRevision && a.Paid == 0 && !a.At.Before(e.IssuedAt) && !a.At.After(now) &&
		p.Draft == want && want.Intent.TrialWriteScope == scope && want.Intent.Operation == "draft" && want.Intent.PullNumber == 0
}

func (j trialJournal) reserveRepairDraft(d repairDraftIntent) error {
	if d.Intent.TrialWriteScope != j.scope || d.Intent.Operation != "draft" || d.Intent.PullNumber != 0 ||
		!contracts.IsDigest(d.Intent.RequestSHA256) || !contracts.IsDigest(d.Enrollment) || !contracts.IsDigest(d.Handoff) ||
		d.Run.WorkflowID == "" || d.Run.RunID == "" || d.Intent.Head == "" || d.Intent.Head == j.scope.Base {
		return errRepairJournal
	}
	return j.record("intent-pull", d)
}

// Read the original records again after network I/O. Never manufacture a
// missing receipt from the current remote head or a previous ready PR.
func (j trialJournal) repairRecords(want repairDraftIntent, e contracts.Enrollment, now time.Time) (repairPublication, error) {
	var empty, p repairPublication
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return empty, errRepairJournal
	}
	defer root.Close()
	var dispatch repairDispatch
	missing := false
	for name, out := range map[string]any{"draft-dispatch.json": &dispatch, "admitted.json": &p.Admission, "intent-pull.json": &p.Draft, "opened.json": &p.Pull} {
		data, err := readPrivateDeliveryData(name, 8192, root)
		if name == "opened.json" && errors.Is(err, fs.ErrNotExist) {
			missing = true
			continue
		}
		if err != nil || len(data) > 8192 || jsoninput.Decode(data, out) != nil {
			return empty, errRepairJournal
		}
	}
	if !p.matches(j.scope, want, e, now) || !dispatch.confirms(want, e, p.Admission.At, now) || dispatch.App.Target.Deadline.After(e.ExpiresAt) {
		return empty, errRepairJournal
	}
	p.DispatchSHA256, err = contracts.Digest(dispatch)
	if err != nil {
		return empty, errRepairJournal
	}
	if missing {
		return p, fs.ErrNotExist
	}
	if p.Pull.Validate() != nil || p.Pull.Scope != e.Scope || p.Pull.Base != p.Admission.Base || p.Pull.Head != want.Intent.Head {
		return empty, errRepairJournal
	}
	return p, nil
}

// reconcileDraft records only a confirmed, previously missing receipt.
// Competing recovery attempts cannot overwrite an existing receipt.
func (j trialJournal) reconcileDraft(ctx context.Context, want repairDraftIntent, e contracts.Enrollment, now func() time.Time, find func(time.Time) (contracts.ReviewPullIdentity, error)) error {
	current := func() (repairPublication, error) {
		at := now().UTC()
		if e.Delivery == nil || !at.Before(e.ExpiresAt) || ctx.Err() != nil {
			return repairPublication{}, errRepairJournal
		}
		return j.repairRecords(want, e, at)
	}
	before, err := current()
	if err != fs.ErrNotExist {
		return err
	}
	id, err := find(before.Admission.At)
	if err != nil {
		return err
	}
	after, err := current()
	if err != fs.ErrNotExist || before != after || id.Validate() != nil || id.Scope != e.Scope || id.Base != e.BaseRevision || id.Head != want.Intent.Head {
		return errRepairJournal
	}
	return j.record("opened", id)
}

func (c *Controller) restoreFirstRepairHandoff(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, correction string) (contracts.DraftRepair, contracts.Admission, error) {
	var empty contracts.DraftRepair
	e := c.enrollment
	pin, err := contracts.Digest(cfg)
	if err != nil || c.installation == nil || cfg.Task == nil || cfg.ProviderSettingsRoot == "" || e.Delivery == nil || e.Delivery.ConfigSHA256 != pin ||
		!m.DeliverCandidate || m.Validate(e, c.now().UTC()) != nil || e.Delivery.FundedPublicTask || cfg.RepairGrant != e.Delivery.RepairGrant {
		return empty, contracts.Admission{}, errRepairJournal
	}
	g := cfg.RepairGrant
	digest, err := contracts.Digest(m)
	if err != nil || g.Validate() != nil || digest != g.ManifestSHA256 || contracts.SHA256([]byte(correction)) != g.CorrectionSHA256 || !contracts.ValidDraftRepairCorrection(correction) {
		return empty, contracts.Admission{}, errRepairJournal
	}
	original, err := c.Status(ctx, r, m)
	if err != nil {
		return empty, contracts.Admission{}, err
	}
	if original.Artifact == nil || original.Delivery == nil || original.Delivery.Receipt == nil || original.Delivery.Receipt.Review == nil {
		return empty, contracts.Admission{}, errRepairJournal
	}
	view := *original.Delivery.Receipt.Review
	first := contracts.DraftRepair{OriginalRun: original.Run, OriginalRequestSHA256: digest, OriginalReview: view, HandoffEvidenceSHA256: original.Artifact.SHA256}
	if err := first.CheckOriginal(original); err != nil {
		return empty, contracts.Admission{}, err
	}
	if _, err = c.CheckRestore(ctx, r, m, original, cfg.CandidateRoot); err != nil {
		return empty, contracts.Admission{}, err
	}
	if err = cfg.checkDraftRepairPrompt(ctx, e, original.Delivery.Call, view, correction); err != nil {
		return empty, contracts.Admission{}, err
	}
	return first, original, nil
}

// prepareDelegatedRepair can recover a lost local receipt but never writes to GitHub. Its output still requires service
// signing, reservation and admission. No owner UID or repair text is read
// from the GitHub response.
func (c *Controller) prepareDelegatedRepair(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, home, correction string) (contracts.DraftRepair, contracts.ReviewPullIdentity, error) {
	var empty contracts.DraftRepair
	first, original, err := c.restoreFirstRepairHandoff(ctx, r, m, cfg, correction)
	if err != nil {
		return empty, contracts.ReviewPullIdentity{}, err
	}
	e, g := c.enrollment, cfg.RepairGrant
	s, err := providerconfig.Load(cfg.ProviderSettingsRoot)
	if err != nil || s.Revision != g.SettingsRevision {
		return empty, contracts.ReviewPullIdentity{}, errRepairJournal
	}
	policy, err := s.ReleasePolicy(e.Scope)
	if err != nil || policy.Delegation == nil || policy.Delegation.Trial == nil {
		return empty, contracts.ReviewPullIdentity{}, errRepairJournal
	}
	pub := github.TrialPublisher{Target: github.DelegatedTarget{Repository: g.Repository, Issue: g.Issue, Criteria: g.CriteriaSHA256, Pull: contracts.ReviewPullIdentity{Base: e.BaseRevision}}, Installation: policy.Delegation.Trial.Publisher}
	j := trialJournal{dir: filepath.Join(home, fmt.Sprintf("trial-%d-%d", g.Repository.ID, g.Issue)), scope: pub.WriteScope(), output: io.Discard}
	want, err := j.draftIntent(e, first, pub.Installation)
	if err != nil {
		return empty, contracts.ReviewPullIdentity{}, err
	}
	branch, err := j.originalEvidence(e, want, c.now().UTC())
	if err != nil {
		return empty, contracts.ReviewPullIdentity{}, err
	}
	if err := j.reconcileDraft(ctx, want, e, c.now, func(at time.Time) (contracts.ReviewPullIdentity, error) {
		return providerconfig.RecoverRepairDraft(ctx, cfg.ProviderSettingsRoot, e, want.Intent, want.marker(), at)
	}); err != nil {
		return empty, contracts.ReviewPullIdentity{}, err
	}
	proof, feedback, err := j.observeRepair(ctx, want, e, c.now, func(pull contracts.ReviewPullIdentity, publication string) (contracts.DraftRepairFeedback, error) {
		ci, err := providerconfig.ObserveDraftCI(ctx, cfg.ProviderSettingsRoot, e, pull, publication)
		if err != nil {
			return contracts.DraftRepairFeedback{}, err
		}
		if ci.Failure.Kind != contracts.DraftRepairCheckFailure || j.confirmFirstCI(ci, false) != nil {
			return contracts.DraftRepairFeedback{}, errRepairJournal
		}
		return ci.Failure, nil
	})
	if err != nil {
		return empty, contracts.ReviewPullIdentity{}, err
	}
	if current, err := j.originalEvidence(e, want, c.now().UTC()); err != nil || current != branch {
		return empty, contracts.ReviewPullIdentity{}, errRepairJournal
	}
	decision, err := contracts.PrepareServiceRepair(e, m, original, proof.Pull, feedback.PublicationSHA256, feedback, correction, c.now().UTC())
	if err != nil {
		return empty, contracts.ReviewPullIdentity{}, err
	}
	return decision, proof.Pull, nil
}

func (j trialJournal) observeRepair(ctx context.Context, want repairDraftIntent, e contracts.Enrollment, now func() time.Time, read func(contracts.ReviewPullIdentity, string) (contracts.DraftRepairFeedback, error)) (repairPublication, contracts.DraftRepairFeedback, error) {
	var empty repairPublication
	var none contracts.DraftRepairFeedback
	if e.Delivery == nil || ctx.Err() != nil {
		return empty, none, errRepairJournal
	}
	current := func() (repairPublication, error) {
		at := now().UTC()
		if !at.Before(e.ExpiresAt) {
			return empty, errRepairJournal
		}
		return j.repairRecords(want, e, at)
	}
	before, err := current()
	if err != nil {
		return empty, none, err
	}
	publication, err := contracts.Digest(before)
	if err != nil {
		return empty, none, err
	}
	feedback, err := read(before.Pull, publication)
	if err != nil {
		return empty, none, err
	}
	after, err := current()
	if err != nil || before != after || ctx.Err() != nil || feedback.PublicationSHA256 != publication {
		return empty, none, errRepairJournal
	}
	return before, feedback, nil
}

func (j trialJournal) draftIntent(e contracts.Enrollment, first contracts.DraftRepair, publisher github.AppInstallationTarget) (repairDraftIntent, error) {
	pin, err := contracts.Digest(e)
	if err != nil {
		return repairDraftIntent{}, err
	}
	d := repairDraftIntent{Publisher: publisher, Enrollment: pin, Run: first.OriginalRun, Handoff: first.HandoffEvidenceSHA256}
	raw, err := github.RepairDraftBody(j.scope, d.marker())
	if err != nil {
		return repairDraftIntent{}, err
	}
	d.Intent = github.TrialWriteIntent{Operation: "draft", TrialWriteScope: j.scope, Head: first.OriginalReview.CandidateRevision, RequestSHA256: contracts.SHA256(raw)}
	return d, nil
}

// Keep local enrollment and artifact digests out of the public PR body.
func (d repairDraftIntent) marker() string {
	return github.RepairHandoffMarker(d.Enrollment, d.Handoff)
}
