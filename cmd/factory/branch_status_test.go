package main

import (
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
)

func TestPushStatusPins(t *testing.T) {
	pin := contracts.SHA256([]byte("digest"))
	good := stageOptions{by: "factory", approval: "push", approvalDigest: pin, receipt: "record", receiptDigest: pin}
	for _, s := range []stageOptions{{}, {by: "operator"}, good} {
		if err := s.validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, mutate := range []func(*stageOptions){
		func(s *stageOptions) { s.by = "operator" }, func(s *stageOptions) { s.by = "" }, func(s *stageOptions) { s.receiptDigest = "" }, func(s *stageOptions) { s.approvalDigest = "missing" }, func(s *stageOptions) { s.receipt = "" }, func(s *stageOptions) { s.approval = "" }} {
		changed := good
		mutate(&changed)
		if changed.validate() == nil {
			t.Fatal("accepted inconsistent flags")
		}
	}
}

func TestPushReceipt(t *testing.T) {
	now := time.Now().UTC()
	target := github.Target{HeadSHA: "candidate", BaseSHA: "base", Deadline: now.Add(-time.Minute)}
	app := github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 1, InstallationID: 2, AccountID: 3}
	approval := control.PublicationApproval{ApprovedAt: now.Add(-4 * time.Minute), AppInstallation: app}
	expiry := now.Add(30 * time.Minute)
	receipt := func() github.BranchCreation {
		return github.BranchCreation{SchemaVersion: contracts.Version, State: "branch_observed", Reason: "exact_candidate_branch_observed", DispatchStatus: "attempted",
			GitPush:  &github.GitPushObservation{ProcessStarted: true, State: "new_ref_acknowledged", Reason: "git_reported_new_ref"},
			AppScope: &github.AppScopeObservation{SchemaVersion: contracts.Version, Target: target, Installation: app, State: "verified", Reason: "app_scope_verified_and_revoked", Effect: "push", Permission: "contents:write", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now.Add(-2 * time.Minute), ExpiresAt: &expiry},
			Observation: &github.BranchPushObservation{SchemaVersion: contracts.Version, State: "branch_observed", Reason: "exact_candidate_branch_observed", Target: target, ObservedAt: now.Add(-2 * time.Minute), Branches: &github.DraftBranchObservation{
				Base: github.DraftBranchRef{State: "matches_intent", SHA: target.BaseSHA}, Head: github.DraftBranchRef{State: "matches_intent", SHA: target.HeadSHA}}}}
	}
	if got, err := receipt().PushTokenStatus(target, app, approval.ApprovedAt, now); err != nil || got != "revoked" {
		t.Fatalf("%s %v", got, err)
	}
	lost := receipt()
	lost.State, lost.Reason = "unconfirmed", "token_revocation_unconfirmed"
	lost.AppScope.State, lost.AppScope.Reason, lost.AppScope.RevocationStatus = lost.State, lost.Reason, "unconfirmed"
	for at, want := range map[time.Time]string{now: "unconfirmed", expiry.Add(-time.Nanosecond): "unconfirmed", expiry: "expired"} {
		if got, err := lost.PushTokenStatus(target, app, approval.ApprovedAt, at); err != nil || got != want {
			t.Fatalf("want %s, got %s %v", want, got, err)
		}
	}
	for _, mutate := range []func(*github.BranchCreation){
		func(r *github.BranchCreation) { r.AppScope = nil }, func(r *github.BranchCreation) { r.AppScope.Installation.AppID++ },
		func(r *github.BranchCreation) { r.AppScope.Target.HeadBranch = "other" }, func(r *github.BranchCreation) { r.Observation.Branches.Head.SHA = "moved" },
		func(r *github.BranchCreation) { r.Observation.Branches.Base.SHA = "different" }, func(r *github.BranchCreation) { r.AppScope.RevocationStatus = "unconfirmed" },
		func(r *github.BranchCreation) { r.AppScope.ExpiresAt = nil }, func(r *github.BranchCreation) { r.GitPush.State = "unconfirmed" },
		func(r *github.BranchCreation) { r.Observation.ObservedAt = now.Add(time.Minute) }, func(r *github.BranchCreation) { r.Observation = nil }} {
		r := receipt()
		mutate(&r)
		if _, err := r.PushTokenStatus(target, app, approval.ApprovedAt, now); err == nil {
			t.Fatal("accepted inconsistent proof")
		}
	}
}
