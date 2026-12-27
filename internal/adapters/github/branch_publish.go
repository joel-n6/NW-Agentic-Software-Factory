package github

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// BranchCreation keeps the reservation, Git transport, token cleanup and
// independent public ref observation distinct.
type BranchCreation struct {
	SchemaVersion  int                    `json:"schema_version"`
	State          string                 `json:"state"`
	Reason         string                 `json:"reason"`
	DispatchStatus string                 `json:"dispatch_status"`
	AppScope       *AppScopeObservation   `json:"app_scope,omitempty"`
	GitPush        *GitPushObservation    `json:"git_push,omitempty"`
	Observation    *BranchPushObservation `json:"observation,omitempty"`
	RetryAt        time.Time              `json:"retry_at,omitzero"`
}

const branchDispatchTimeout = 60 * time.Second

type candidateBranchPush func(context.Context, string, Target, string, string) GitPushObservation

// CreateBranch attempts to create one new branch from a verified private Git
// object store. The caller's reserve callback consumes the exact approval
// durably before any Git push.
func CreateBranch(ctx context.Context, e contracts.Enrollment, intent DraftIntent, installation AppInstallationTarget,
	objectDirectory, objectFormat string, jwt io.Reader, reserve func(context.Context) error) (BranchCreation, error) {
	if err := gitPushAvailable(); err != nil {
		return BranchCreation{SchemaVersion: contracts.Version, State: "blocked", Reason: "native_git_push_unavailable",
			DispatchStatus: "not_attempted"}, err
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return createBranch(ctx, e, intent, installation, objectDirectory, objectFormat, jwt, reserve, client,
		apiOrigin, time.Now, pushGitCandidate)
}

func createBranch(ctx context.Context, e contracts.Enrollment, intent DraftIntent, installation AppInstallationTarget,
	objectDirectory, objectFormat string, jwt io.Reader, reserve func(context.Context) error,
	client *http.Client, origin string, now func() time.Time, push candidateBranchPush) (BranchCreation, error) {
	out := BranchCreation{SchemaVersion: contracts.Version, State: "blocked", DispatchStatus: "not_attempted"}
	if reserve == nil || !filepath.IsAbs(objectDirectory) {
		return out, contracts.Reject(contracts.CodeInvalid, "branch creation requires a verified object store and durable reservation")
	}
	t := intent.Target
	started := now()
	if _, err := stagedDraftWindow(e, intent, started); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, min(branchDispatchTimeout, t.Deadline.Sub(started)))
	defer cancel()
	if err := verifyBranchPush(ctx, e, t, installation, objectFormat, client, origin, now); err != nil {
		return out, err
	}

	var interrupted bool
	var recheckRetry time.Time
	var recheckLimited bool
	scope, err := withAppScope(ctx, e, t, installation, "push", jwt, client, origin, apiVersion, now, intent.AppBotID,
		func(ctx context.Context, _ *appScopeHTTP, token string, expiry time.Time) error {
			deadline := t.Deadline
			if expiry.Before(deadline) {
				deadline = expiry
			}
			remaining := deadline.Sub(now())
			if ctx.Err() != nil || remaining <= 0 {
				return contracts.Reject(contracts.CodeExpired, "branch dispatch window ended before reservation")
			}
			ctx, stop := context.WithTimeout(ctx, remaining)
			defer stop()
			if err := verifyBranchPushRefs(ctx, e, t, installation, objectFormat, client, origin, now,
				func(retry time.Time) { recheckLimited = true; recheckRetry = retry }); err != nil {
				return err
			}
			if ctx.Err() != nil || !now().Before(deadline) {
				return contracts.Reject(contracts.CodeExpired, "branch dispatch window ended before reservation")
			}
			if err := reserve(ctx); err != nil {
				return err
			}
			out.DispatchStatus = "reserved"
			remaining = deadline.Sub(now())
			if ctx.Err() != nil || remaining <= 0 {
				return contracts.Reject(contracts.CodeUnknown, "branch dispatch window ended after reservation")
			}
			pushContext, stop := context.WithTimeout(ctx, min(timeout, remaining))
			defer stop()
			observation := push(pushContext, objectDirectory, t, objectFormat, token)
			interrupted = pushContext.Err() != nil || !now().Before(deadline)
			out.GitPush = &observation
			if observation.ProcessStarted {
				out.DispatchStatus = "attempted"
			}
			return nil
		})
	if scope.SchemaVersion != 0 {
		out.AppScope = &scope
	}
	out.RetryAt = recheckRetry
	if out.DispatchStatus == "not_attempted" {
		if err == nil || scope.RevocationStatus == "unconfirmed" {
			out.State, out.Reason = scope.State, scope.Reason
			if err != nil && recheckLimited {
				return out, err
			}
			return out, nil
		}
		if recheckLimited {
			out.Reason = "public_recheck_rate_limited"
		}
		return out, err
	}
	interrupted = interrupted || ctx.Err() != nil
	out.State, out.Reason = "unconfirmed", "branch_effect_unconfirmed"
	// Inspect the original target once even if the transport was canceled.
	// A matching ref establishes its observed state only.
	readback, readbackErr := observeBranchPush(context.WithoutCancel(ctx), e, t, installation, client, origin, now)
	if readbackErr == nil {
		out.Observation = &readback
	}
	switch {
	case scope.RevocationStatus != "revoked":
		out.Reason = "token_revocation_unconfirmed"
	case err != nil:
		out.Reason = "dispatch_window_ended_after_reservation"
	case interrupted:
		out.Reason = "branch_dispatch_interrupted"
	case readbackErr != nil:
		out.Reason = "branch_readback_unconfirmed"
	case out.GitPush == nil:
		out.Reason = "git_push_unconfirmed"
	case out.GitPush.State != "new_ref_acknowledged" || !out.GitPush.ProcessStarted:
		out.Reason = out.GitPush.Reason
	case readback.State == "branch_observed":
		out.State, out.Reason = readback.State, readback.Reason
	}
	return out, nil
}

// PushTokenStatus inspects a retained receipt against an independently verified push approval.
// Never infer cleanup from the public ref or the approval deadline. A lost
// revocation reply can only be retired at the recorded token expiry.
func (receipt BranchCreation) PushTokenStatus(t Target, app AppInstallationTarget, approvedAt, now time.Time) (string, error) {
	scope, push, obs := receipt.AppScope, receipt.GitPush, receipt.Observation
	if receipt.SchemaVersion != contracts.Version || receipt.DispatchStatus != "attempted" ||
		scope == nil || scope.SchemaVersion != contracts.Version || scope.Target != t || scope.Installation != app ||
		scope.Effect != "push" || scope.Permission != "contents:write" || scope.MintStatus != "issued" ||
		scope.ExpiresAt == nil || !scope.ExpiresAt.After(approvedAt) || scope.ExpiresAt.After(scope.ObservedAt.Add(61*time.Minute)) ||
		scope.ObservedAt.Before(approvedAt) || scope.ObservedAt.After(now) ||
		push == nil || !push.ProcessStarted || push.State != "new_ref_acknowledged" || push.Reason != "git_reported_new_ref" ||
		obs == nil || obs.SchemaVersion != contracts.Version || obs.Target != t || obs.State != "branch_observed" || obs.Reason != "exact_candidate_branch_observed" ||
		obs.ObservedAt.Before(scope.ObservedAt) || obs.ObservedAt.After(now) || obs.Branches == nil ||
		obs.Branches.Base.State != "matches_intent" || obs.Branches.Base.SHA != t.BaseSHA ||
		obs.Branches.Head.State != "matches_intent" || obs.Branches.Head.SHA != t.HeadSHA {
		return "", contracts.Reject(contracts.CodeConflict, "push receipt does not confirm the original push and both exact refs; reconcile the branch")
	}
	if receipt.State == "branch_observed" && receipt.Reason == obs.Reason && scope.State == "verified" && scope.Reason == "app_scope_verified_and_revoked" && scope.RevocationStatus == "revoked" {
		return "revoked", nil
	}
	if receipt.State == "unconfirmed" && receipt.Reason == "token_revocation_unconfirmed" && scope.State == "unconfirmed" && scope.Reason == receipt.Reason && scope.RevocationStatus == "unconfirmed" {
		if now.Before(*scope.ExpiresAt) {
			return "unconfirmed", nil
		}
		return "expired", nil
	}
	return "", contracts.Reject(contracts.CodeConflict, "inconsistent push or cleanup status; reconcile the original operation")
}
