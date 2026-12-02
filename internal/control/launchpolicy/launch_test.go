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
