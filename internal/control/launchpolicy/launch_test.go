package launchpolicy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/profiles"
)

func TestManagedLaunchUsesMeasuredIdentityAndIndependentGrant(t *testing.T) {
	now := time.Date(2026, 12, 2, 5, 0, 0, 0, time.UTC)
	ref := contracts.LaunchRef{
		Scope:  contracts.Scope{ProjectID: "p", RepositoryID: "r", SourceID: "s"},
		Run:    contracts.RunRef{WorkflowID: "workflow", RunID: "run"},
		StepID: "build", AttemptID: "attempt", LaunchID: "launch",
	}
	profile := contracts.PreparedProfile{
		ManifestSHA256: strings.Repeat("1", 64), ConfigSHA256: "bb8a557585b2141402fcbd51b00b27644c2ed38c2224e19aa3141fbd69a86435",
		SubjectRevision: strings.Repeat("a", 40),
	}
	req := contracts.LaunchRequest{
		SchemaVersion: contracts.Version, Ref: ref, Kind: contracts.KindCodexSmoke, Prepared: &profile,
		RunnerID: "lima-runner", BootID: "boot", IssuedAt: now, Deadline: now.Add(time.Minute),
		OutputLimit: 24, ProfileSHA256: lima.NativeProfileSHA256(), PolicySHA256: policy.Digest(),
	}
	manifest := profiles.Manifest{
		Launch: ref, SubjectRevision: profile.SubjectRevision, Digest: profile.ManifestSHA256,
		Role: "builder", WorktreeAccess: "candidate-write", PolicySHA256: policy.Digest(),
		HarnessSHA256: profiles.CodexSHA256, ContextSHA256: strings.Repeat("3", 64), MCPRoute: profiles.MCPDisabled,
		ModelRoute: profiles.ModelRoute{Model: contracts.CodexSmokeModel},
	}
	identity := lima.Identity{
		RunnerID: req.RunnerID, BootID: req.BootID, NativeProfileSHA256: req.ProfileSHA256,
		RecipeSHA256: strings.Repeat("4", 64),
	}
	facts, err := Inspect(req, manifest, identity, now)
	if err != nil || facts.Effect.WorktreeAccess != "read-only" || facts.Effect.ModelRoute != "synthetic-responses" {
		t.Fatalf("unexpected measured fixture effect: %+v, %v", facts.Effect, err)
	}
	grant := policy.Grant{
		SchemaVersion: 1, GrantID: "approved", Binding: facts.Binding, Effect: facts.Effect,
		NotBefore: now, ExpiresAt: req.Deadline, MaxOutputBytes: 24,
	}
	allow, err := Authorize(context.Background(), grant, req, manifest, identity, now)
	if err != nil || allow.Validate(facts.Binding.RequestSHA256, policy.Digest()) != nil {
		t.Fatalf("valid managed launch lost its grant: %+v, %v", allow, err)
	}
	wantConflict := func(err error) {
		t.Helper()
		var failure *contracts.Error
		if !errors.As(err, &failure) || failure.Code != contracts.CodeConflict {
			t.Fatalf("expected conflict, got %v", err)
		}
	}
	foreign := grant
	foreign.Binding.Launch.Scope.ProjectID = "other"
	_, err = Authorize(context.Background(), foreign, req, manifest, identity, now)
	wantConflict(err)
	moved := identity
	moved.BootID = "rebooted"
	_, err = Inspect(req, manifest, moved, now)
	wantConflict(err)
	otherPolicy := manifest
	otherPolicy.PolicySHA256 = strings.Repeat("0", 64)
	_, err = Inspect(req, otherPolicy, identity, now)
	wantConflict(err)

	gateway := identity
	gateway.SyntheticGateway = true
	_, err = Inspect(req, manifest, gateway, now)
	wantConflict(err)
	gateway.NativeProfileSHA256 = lima.NativeProfileFor(true)
	req.ProfileSHA256 = gateway.NativeProfileSHA256
	gateway.RecipeSHA256 = strings.Repeat("5", 64)
	measured, err := Inspect(req, manifest, gateway, now)
	if err != nil || measured.Effect != policy.SyntheticGatewayEffect() {
		t.Fatalf("unexpected synthetic gateway facts: %+v, %v", measured, err)
	}
	grant.Binding = measured.Binding
	_, err = Authorize(context.Background(), grant, req, manifest, gateway, now)
	wantConflict(err)
	grant.Effect = measured.Effect
	if allowed, err := Authorize(context.Background(), grant, req, manifest, gateway, now); err != nil || !allowed.Allowed {
		t.Fatalf("exact synthetic gateway grant was denied: %+v, %v", allowed, err)
	}
}

func TestFundedPublicTaskRequiresPricedEffectOnTheExactRequest(t *testing.T) {
	now := time.Date(2026, 12, 2, 5, 0, 0, 0, time.UTC)
	ref := contracts.LaunchRef{
		Scope:  contracts.Scope{ProjectID: "p", RepositoryID: "r", SourceID: "s"},
		Run:    contracts.RunRef{WorkflowID: "workflow", RunID: "run"},
		StepID: "builder", AttemptID: "one", LaunchID: "public-file",
	}
	prepared := contracts.PreparedProfile{
		ManifestSHA256: strings.Repeat("1", 64), ConfigSHA256: "7313133b932235e2579bfac625b56cac015d099c9435b5462dfc57ac3a068093",
		SubjectRevision: strings.Repeat("a", 40),
	}
	const preimage = "print(0)\n"
	task := contracts.PublicTaskInput{
		Model: contracts.PublicTaskLunaModel, FundedPublicTask: true, Preimage: preimage,
		Task: contracts.PublicFileTask{SchemaVersion: contracts.Version, File: "sample.py", Instructions: "Correct the output.",
			PreimageSHA256: contracts.SHA256([]byte(preimage)), CheckSHA256: strings.Repeat("2", 64)},
	}
	req := contracts.LaunchRequest{
		SchemaVersion: contracts.Version, Ref: ref, Kind: contracts.KindPublicTaskCodex, Prepared: &prepared,
		PublicTask: &task, RunnerID: "lima-runner", BootID: "boot", IssuedAt: now, Deadline: now.Add(time.Minute),
		OutputLimit: 24, ProfileSHA256: lima.FundedPublicTaskNativeProfileSHA256(), PolicySHA256: policy.Digest(),
	}
	manifest := profiles.Manifest{
		Launch: ref, SubjectRevision: prepared.SubjectRevision, Digest: prepared.ManifestSHA256,
		Role: "builder", WorktreeAccess: "candidate-write", PolicySHA256: policy.Digest(),
		HarnessSHA256: profiles.CodexSHA256, ContextSHA256: strings.Repeat("3", 64), MCPRoute: profiles.MCPDisabled,
		ModelRoute: profiles.ModelRoute{Model: contracts.PublicTaskLunaModel},
	}
	id := lima.Identity{RunnerID: req.RunnerID, BootID: req.BootID, NativeProfileSHA256: req.ProfileSHA256,
		FundedPublicTaskGateway: true, PublicTaskModel: contracts.PublicTaskLunaModel, RecipeSHA256: strings.Repeat("4", 64)}
	facts, err := Inspect(req, manifest, id, now)
	if err != nil || facts.Effect != policy.ReviewedGatewayEffect() {
		t.Fatalf("funded worker did not measure the priced effect: %+v, %v", facts, err)
	}
	grant := policy.Grant{SchemaVersion: 1, GrantID: "approved", Binding: facts.Binding,
		Effect: policy.SyntheticGatewayEffect(), NotBefore: now, ExpiresAt: req.Deadline, MaxOutputBytes: req.OutputLimit}
	if _, err := Authorize(t.Context(), grant, req, manifest, id, now); err == nil {
		t.Fatal("funded worker accepted the synthetic effect grant")
	}
	grant.Effect = facts.Effect
	if _, err := Authorize(t.Context(), grant, req, manifest, id, now); err != nil {
		t.Fatalf("exact priced grant was refused: %v", err)
	}
	replacement := task
	replacement.Task.Instructions = "Different public instructions."
	req.PublicTask = &replacement
	if _, err := Authorize(t.Context(), grant, req, manifest, id, now); err == nil {
		t.Fatal("priced grant accepted a replacement prompt for the same launch")
	}
	req.PublicTask = &task
	id.FundedPublicTaskGateway, id.PublicTaskGateway = false, true
	if _, err := Inspect(req, manifest, id, now); err == nil {
		t.Fatal("funded request was accepted by a synthetic runner identity")
	}
}
