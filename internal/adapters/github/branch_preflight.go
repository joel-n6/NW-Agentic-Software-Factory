package github

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// BranchPushObservation reports the public refs as read. Observing a commit
// cannot attribute a write or authorize a retry.
type BranchPushObservation struct {
	SchemaVersion int                     `json:"schema_version"`
	Target        Target                  `json:"target"`
	State         string                  `json:"state"`
	Reason        string                  `json:"reason"`
	Branches      *DraftBranchObservation `json:"branches,omitempty"`
	ObservedAt    time.Time               `json:"observed_at"`
	APIRequests   int                     `json:"api_requests"`
	RetryAt       time.Time               `json:"retry_at,omitzero"`
}

// VerifyBranchPush verifies the public side of the disposable publishing
// profile. The caller independently verifies the candidate and grants.
func VerifyBranchPush(ctx context.Context, e contracts.Enrollment, t Target, app AppInstallationTarget, objectFormat string) error {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return verifyBranchPush(ctx, e, t, app, objectFormat, client, apiOrigin, time.Now)
}

func verifyBranchPush(ctx context.Context, e contracts.Enrollment, t Target, app AppInstallationTarget, objectFormat string,
	client *http.Client, origin string, now func() time.Time) error {
	return checkBranchPush(ctx, e, t, app, objectFormat, client, origin, now, true, nil)
}

func verifyBranchPushRefs(ctx context.Context, e contracts.Enrollment, t Target, app AppInstallationTarget, objectFormat string,
	client *http.Client, origin string, now func() time.Time, onRetry func(time.Time)) error {
	return checkBranchPush(ctx, e, t, app, objectFormat, client, origin, now, false, onRetry)
}

func checkBranchPush(ctx context.Context, e contracts.Enrollment, t Target, app AppInstallationTarget, objectFormat string,
	client *http.Client, origin string, now func() time.Time, workflow bool, onRetry func(time.Time)) (failure error) {
	window, err := fixturePublicationWindow(e, t, now())
	if err != nil {
		return err
	}
	if err := validateBranchAccount(app); err != nil {
		return err
	}
	if objectFormat != "sha1" && objectFormat != "sha256" {
		return contracts.Reject(contracts.CodeInvalid, "branch publication requires a supported Git object format from the verified bundle")
	}
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	requests := probe{client: client, origin: origin, now: now, inspectRateLimitBody: true}
	defer func() {
		if failure == nil || len(requests.rateLimits) == 0 {
			return
		}
		message := "GitHub limited anonymous branch checks. Do not rerun branch-create; wait at least one minute, then use read-only branch-reconcile"
		retry := requests.retryAt(now())
		if onRetry != nil {
			onRetry(retry)
		}
		if !retry.IsZero() {
			message = "GitHub limited anonymous branch checks. Do not rerun branch-create; use read-only branch-reconcile at or after " + retry.Format(time.RFC3339Nano)
		}
		failure = contracts.WithCause(contracts.CodeUnknown, message, failure)
	}()
	root := "/repos/" + t.Owner + "/" + t.Repository
	if err := checkBranchAccount(ctx, &requests, root, t, app.AccountID); err != nil {
		return err
	}
	var format struct {
		HashAlgorithm string `json:"hash_algorithm"`
	}
	if _, reason := requests.get(ctx, root+"/hash-algorithm", &format); reason != "" || format.HashAlgorithm == "" {
		return contracts.Reject(contracts.CodeUnknown, "cannot verify the publication repository Git object format")
	}
	if format.HashAlgorithm != objectFormat {
		return contracts.Reject(contracts.CodeConflict, "publication repository Git object format differs from the verified bundle")
	}
	if err := checkProtectedFixtureBase(ctx, &requests, root, t); err != nil {
		return err
	}
	if err := checkUnusedFixtureBranch(ctx, &requests, root, t); err != nil {
		return err
	}
	if err := checkUnusedDraftHead(ctx, &requests, root, t); err != nil {
		return err
	}
	if err := checkStagedPublicationRules(ctx, &requests, root, t); err != nil {
		return err
	}
	if workflow {
		if err := checkStagedWorkflow(ctx, &requests, root, t.BaseSHA, "", make(map[string]bool, 1)); err != nil {
			return err
		}
	}
	if err := checkBranchAccount(ctx, &requests, root, t, app.AccountID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return contracts.WithCause(contracts.CodeUnknown, "branch preflight window ended", err)
	}
	_, err = fixturePublicationWindow(e, t, now())
	return err
}

func validateBranchAccount(app AppInstallationTarget) error {
	if app.SchemaVersion != contracts.Version || app.AccountID == 0 {
		return contracts.Reject(contracts.CodeInvalid, "branch observation requires the reviewed repository account")
	}
	return nil
}

func checkBranchAccount(ctx context.Context, requests *probe, root string, t Target, expectedID uint64) error {
	repo, err := readFixtureRepository(ctx, requests, root, t)
	if err != nil {
		return err
	}
	if repo.Owner.ID != expectedID || !strings.EqualFold(repo.Owner.Login, t.Owner) ||
		(repo.Owner.Type != "User" && repo.Owner.Type != "Organization") {
		return contracts.Reject(contracts.CodeConflict, "publication repository owner differs from the reviewed account")
	}
	return nil
}

func readBranchInventory(ctx context.Context, requests *probe, root, prefix, expectedSHA string) ([]reference, string) {
	var refs *[]reference
	header, reason := requests.get(ctx, root+"/git/matching-refs/heads/"+prefix, &refs)
	if reason != "" {
		return nil, reason
	}
	if refs == nil || len(*refs) >= 100 || len(header.Values("Link")) != 0 {
		return nil, "ref_inventory_incomplete"
	}
	fullPrefix := "refs/heads/" + prefix
	seen := make(map[string]bool, len(*refs))
	for _, ref := range *refs {
		if !ref.valid() || len(ref.Object.SHA) != len(expectedSHA) || !strings.HasPrefix(ref.Name, fullPrefix) || seen[ref.Name] {
			return nil, "ref_inventory_inconsistent"
		}
		seen[ref.Name] = true
	}
	return *refs, ""
}

func checkUnusedFixtureBranch(ctx context.Context, requests *probe, root string, t Target) error {
	// Check the namespace as well as the exact head. A branch at an ancestor
	// or descendant path prevents creating the intended Git ref.
	refs, reason := readBranchInventory(ctx, requests, root, "factory-fixture", t.HeadSHA)
	if reason != "" {
		return contracts.Reject(contracts.CodeUnknown, "cannot verify the unused fixture branch: "+reason)
	}
	head := "refs/heads/" + t.HeadBranch
	for _, ref := range refs {
		if ref.Name == head || strings.HasPrefix(head, ref.Name+"/") || strings.HasPrefix(ref.Name, head+"/") {
			return contracts.Reject(contracts.CodeConflict, "the fixture head or a conflicting ancestor or descendant already exists")
		}
	}
	return nil
}

// ObserveBranchPush is a credential-free readback of a previously intended
// branch write. It can use the original enrollment beyond its dispatch window.
func ObserveBranchPush(ctx context.Context, e contracts.Enrollment, t Target, app AppInstallationTarget) (BranchPushObservation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeBranchPush(ctx, e, t, app, client, apiOrigin, time.Now)
}

func observeBranchPush(ctx context.Context, e contracts.Enrollment, t Target, app AppInstallationTarget,
	client *http.Client, origin string, now func() time.Time) (out BranchPushObservation, err error) {
	if err := validateFixturePublicationTarget(e, t); err != nil {
		return out, err
	}
	if err := validateBranchAccount(app); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	requests := probe{client: client, origin: origin, now: now}
	root := "/repos/" + t.Owner + "/" + t.Repository
	out = BranchPushObservation{SchemaVersion: contracts.Version, Target: t, State: "unconfirmed"}
	defer func() {
		out.ObservedAt, out.APIRequests = now().UTC(), requests.count
		out.RetryAt = requests.retryAt(out.ObservedAt)
	}()
	if err := checkBranchAccount(ctx, &requests, root, t, app.AccountID); err != nil {
		out.Reason = "repository_identity_unconfirmed_before_refs"
		return out, nil
	}
	base := readBranchPushRef(ctx, &requests, root, t.BaseBranch, t.BaseSHA)
	head := readBranchPushRef(ctx, &requests, root, t.HeadBranch, t.HeadSHA)
	if err := checkBranchAccount(ctx, &requests, root, t, app.AccountID); err != nil {
		out.Reason = "repository_identity_unconfirmed_after_refs"
		return out, nil
	}
	out.Branches = &DraftBranchObservation{Base: base, Head: head}
	switch {
	case base.State == "differs_from_intent", head.State == "differs_from_intent":
		out.State, out.Reason = "blocked", "observed_ref_differs_from_intent"
	case base.State != "matches_intent":
		out.Reason = "enrolled_base_unconfirmed"
	case head.State == "matches_intent":
		out.State, out.Reason = "branch_observed", "exact_candidate_branch_observed"
	case head.State == "not_observed":
		out.State, out.Reason = "branch_not_observed", "exact_candidate_branch_not_observed"
	default:
		out.Reason = "candidate_branch_unconfirmed"
	}
	return out, nil
}

func readBranchPushRef(ctx context.Context, requests *probe, root, branch, expectedSHA string) DraftBranchRef {
	ref := readDraftBranch(ctx, requests, root, branch, expectedSHA)
	if ref.State != "not_observed" {
		return ref
	}
	// The exact ref endpoint's 404 also covers other unavailable resources.
	// Require a successful, complete inventory before reporting an absence.
	refs, reason := readBranchInventory(ctx, requests, root, branch, expectedSHA)
	if reason != "" {
		return DraftBranchRef{State: "unconfirmed", Reason: reason}
	}
	for _, candidate := range refs {
		if candidate.Name == "refs/heads/"+branch {
			return DraftBranchRef{State: "unconfirmed", Reason: "ref_inventory_disagrees"}
		}
	}
	return DraftBranchRef{State: "not_observed", Reason: "exact_ref_not_listed"}
}

type BranchPreflightReport struct {
	SchemaVersion int                   `json:"schema_version"`
	Target        Target                `json:"target"`
	Installation  AppInstallationTarget `json:"installation"`
	State         string                `json:"state"`
	ObjectFormat  string                `json:"object_format"`
	ObservedAt    time.Time             `json:"observed_at"`
}

// ObserveBranchPreflight runs the same public target checks used by a fresh
// branch dispatch. It has no App credential or reservation callback.
func ObserveBranchPreflight(ctx context.Context, e contracts.Enrollment, intent DraftIntent, app AppInstallationTarget,
	objectFormat string,
) (BranchPreflightReport, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeBranchPreflight(ctx, e, intent, app, objectFormat, client, apiOrigin, time.Now)
}

func observeBranchPreflight(ctx context.Context, e contracts.Enrollment, intent DraftIntent, app AppInstallationTarget,
	objectFormat string, client *http.Client, origin string, now func() time.Time,
) (BranchPreflightReport, error) {
	if _, err := stagedDraftWindow(e, intent, now()); err != nil {
		return BranchPreflightReport{}, err
	}
	if app.SchemaVersion != contracts.Version || app.AppID == 0 || app.InstallationID == 0 || app.AccountID == 0 {
		return BranchPreflightReport{}, contracts.Reject(contracts.CodeInvalid, "branch preflight requires the reviewed App, installation and account pins")
	}
	if err := verifyBranchPush(ctx, e, intent.Target, app, objectFormat, client, origin, now); err != nil {
		return BranchPreflightReport{}, err
	}
	return BranchPreflightReport{SchemaVersion: contracts.Version, Target: intent.Target, Installation: app,
		State: "branch_preflight_observed", ObjectFormat: objectFormat, ObservedAt: now().UTC()}, nil
}
