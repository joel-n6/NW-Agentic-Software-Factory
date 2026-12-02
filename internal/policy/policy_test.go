package policy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func reviewInputs() (Grant, Facts) {
	start := time.Date(2026, time.December, 1, 12, 30, 45, 0, time.UTC)
	binding := Binding{
		Launch: contracts.LaunchRef{
			Scope:  contracts.Scope{ProjectID: "project-one", RepositoryID: "repository-a", SourceID: "native"},
			Run:    contracts.RunRef{WorkflowID: "workflow-1", RunID: "run-1"},
			StepID: "build", AttemptID: "attempt-1", LaunchID: "launch-1",
		},
		BaseRevision:   strings.Repeat("a", 64),
		Role:           "builder",
		ManifestSHA256: contracts.SHA256([]byte("manifest")),
		ContextSHA256:  contracts.SHA256([]byte("context")),
		HarnessSHA256:  contracts.SHA256([]byte("harness")),
		RequestSHA256:  contracts.SHA256([]byte("launch request")),
		RecipeSHA256:   contracts.SHA256([]byte("runner recipe")),
		RunnerID:       "runner-one",
		BootID:         "boot-one",
	}
	return Grant{
		SchemaVersion: Version, GrantID: "grant-one", Binding: binding, Effect: FixtureEffect(),
		NotBefore: start, ExpiresAt: start.Add(time.Minute), MaxOutputBytes: 2048,
	}, Facts{
		SchemaVersion: Version, Binding: binding, Effect: FixtureEffect(),
		ObservedAt: start, Deadline: start.Add(time.Minute), OutputLimit: 2048,
	}
}

func newEvaluator(t *testing.T) *Evaluator {
	t.Helper()
	evaluator, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return evaluator
}

func verifyDecisionDigest(t *testing.T, d Decision) {
	t.Helper()
	got := d.Digest
	d.Digest = ""
	want, err := contracts.Digest(d)
	if err != nil || got != want {
		t.Fatalf("decision does not have a valid evidence digest: %v", err)
	}
}

func TestExactReviewedGrantAllowsAtBoundary(t *testing.T) {
	evaluator := newEvaluator(t)
	grant, facts := reviewInputs()
	for _, role := range []string{"builder", "reviewer"} {
		grant.Binding.Role, facts.Binding.Role = role, role
		d, err := evaluator.Evaluate(t.Context(), grant, facts)
		if err != nil || !d.Allowed || d.Reason != ReasonAllowed {
			t.Fatalf("exact reviewed %s grant denied: %+v %v", role, d, err)
		}
		wantGrant, err := contracts.Digest(grant)
		if err != nil {
			t.Fatal(err)
		}
		wantFacts, err := contracts.Digest(facts)
		if err != nil {
			t.Fatal(err)
		}
		if d.GrantSHA256 != wantGrant || d.FactsSHA256 != wantFacts || d.PolicySHA256 != evaluator.Digest() ||
			d.PolicySHA256 != contracts.SHA256([]byte(rules)) {
			t.Fatalf("decision did not bind exact inputs and policy: %+v", d)
		}
		verifyDecisionDigest(t, d)
		repeat, err := evaluator.Evaluate(t.Context(), grant, facts)
		if err != nil || repeat != d {
			t.Fatalf("same inputs changed the decision: %+v %v", repeat, err)
		}
	}
}

func TestBindingAndCapabilityDriftDeny(t *testing.T) {
	evaluator := newEvaluator(t)
	for name, change := range map[string]func(*Grant, *Facts){
		"project":        func(_ *Grant, f *Facts) { f.Binding.Launch.Scope.ProjectID = "project-two" },
		"repository":     func(_ *Grant, f *Facts) { f.Binding.Launch.Scope.RepositoryID = "repository-b" },
		"source":         func(_ *Grant, f *Facts) { f.Binding.Launch.Scope.SourceID = "beads" },
		"workflow":       func(_ *Grant, f *Facts) { f.Binding.Launch.Run.WorkflowID = "workflow-2" },
		"run":            func(_ *Grant, f *Facts) { f.Binding.Launch.Run.RunID = "run-2" },
		"step":           func(_ *Grant, f *Facts) { f.Binding.Launch.StepID = "review" },
		"attempt":        func(_ *Grant, f *Facts) { f.Binding.Launch.AttemptID = "attempt-2" },
		"launch":         func(_ *Grant, f *Facts) { f.Binding.Launch.LaunchID = "launch-2" },
		"base":           func(_ *Grant, f *Facts) { f.Binding.BaseRevision = strings.Repeat("b", 40) },
		"role":           func(_ *Grant, f *Facts) { f.Binding.Role = "reviewer" },
		"manifest":       func(_ *Grant, f *Facts) { f.Binding.ManifestSHA256 = contracts.SHA256([]byte("other manifest")) },
		"context":        func(_ *Grant, f *Facts) { f.Binding.ContextSHA256 = contracts.SHA256([]byte("other context")) },
		"harness":        func(_ *Grant, f *Facts) { f.Binding.HarnessSHA256 = contracts.SHA256([]byte("other harness")) },
		"request":        func(_ *Grant, f *Facts) { f.Binding.RequestSHA256 = contracts.SHA256([]byte("other request")) },
		"recipe":         func(_ *Grant, f *Facts) { f.Binding.RecipeSHA256 = contracts.SHA256([]byte("other recipe")) },
		"runner":         func(_ *Grant, f *Facts) { f.Binding.RunnerID = "runner-two" },
		"boot":           func(_ *Grant, f *Facts) { f.Binding.BootID = "boot-two" },
		"observed early": func(g *Grant, f *Facts) { f.ObservedAt = g.NotBefore.Add(-time.Nanosecond) },
		"deadline beyond grant": func(g *Grant, f *Facts) {
			g.ExpiresAt = f.Deadline.Add(-time.Nanosecond)
		},
		"output exceeds grant":       func(g *Grant, _ *Facts) { g.MaxOutputBytes-- },
		"matching unknown role":      func(g *Grant, f *Facts) { g.Binding.Role, f.Binding.Role = "other", "other" },
		"changed effective worktree": func(_ *Grant, f *Facts) { f.Effect.WorktreeAccess = "candidate-write" },
		"matching unsafe output target": func(g *Grant, f *Facts) {
			g.Effect.Publication, f.Effect.Publication = "allowed", "allowed"
		},
		"matching live credentials": func(g *Grant, f *Facts) {
			g.Effect.Credentials, f.Effect.Credentials = "live", "live"
		},
		"matching external route": func(g *Grant, f *Facts) {
			g.Effect.ModelRoute, f.Effect.ModelRoute = "public-api", "public-api"
		},
		"matching MCP":    func(g *Grant, f *Facts) { g.Effect.MCPRoute, f.Effect.MCPRoute = "enabled", "enabled" },
		"matching egress": func(g *Grant, f *Facts) { g.Effect.Network, f.Effect.Network = "external", "external" },
		"matching writable repository": func(g *Grant, f *Facts) {
			g.Effect.RepositoryWrites, f.Effect.RepositoryWrites = "allowed", "allowed"
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			grant, facts := reviewInputs()
			change(&grant, &facts)
			d, err := evaluator.Evaluate(t.Context(), grant, facts)
			if err != nil || d.Allowed || d.Reason != ReasonDenied ||
				!contracts.IsDigest(d.GrantSHA256) || !contracts.IsDigest(d.FactsSHA256) {
				t.Fatalf("drift did not produce a bound denial: %+v %v", d, err)
			}
			verifyDecisionDigest(t, d)
		})
	}
}

func TestCandidateCheckGrantAllowsOnlyReadOnlyVerifier(t *testing.T) {
	evaluator := newEvaluator(t)
	grant, facts := reviewInputs()
	binding := facts.Binding
	binding.Role = "verifier"
	binding.Launch.StepID = "verifier"
	binding.ManifestSHA256, binding.ContextSHA256, binding.HarnessSHA256 = "", "", ""
	binding.CandidateCheckSHA256 = contracts.SHA256([]byte("reviewed candidate check"))
	grant.Binding, facts.Binding = binding, binding
	grant.Effect, facts.Effect = CandidateCheckEffect(), CandidateCheckEffect()
	if decision, err := evaluator.Evaluate(t.Context(), grant, facts); err != nil || !decision.Allowed {
		t.Fatalf("reviewed verifier was denied: %+v %v", decision, err)
	}
	grant.Effect.WorktreeAccess, facts.Effect.WorktreeAccess = "candidate-write", "candidate-write"
	if decision, err := evaluator.Evaluate(t.Context(), grant, facts); err != nil || decision.Allowed {
		t.Fatalf("matched grant elevated verifier writes: %+v %v", decision, err)
	}
}

func TestUnknownInvalidOrCancelledFactsFailClosed(t *testing.T) {
	evaluator := newEvaluator(t)
	for name, change := range map[string]func(*Grant, *Facts){
		"absent grant":          func(g *Grant, _ *Facts) { *g = Grant{} },
		"unknown schema":        func(_ *Grant, f *Facts) { f.SchemaVersion++ },
		"missing effect":        func(_ *Grant, f *Facts) { f.Effect.Publication = "" },
		"symbolic Git revision": func(_ *Grant, f *Facts) { f.Binding.BaseRevision = "HEAD" },
		"unknown capacity":      func(_ *Grant, f *Facts) { f.OutputLimit = 0 },
		"exceeds runtime cap":   func(_ *Grant, f *Facts) { f.OutputLimit = contracts.MaxLaunchOutput + 1 },
		"missing observation":   func(_ *Grant, f *Facts) { f.ObservedAt = time.Time{} },
		"expired observation":   func(_ *Grant, f *Facts) { f.ObservedAt = f.Deadline },
		"non-UTC deadline":      func(_ *Grant, f *Facts) { f.Deadline = f.Deadline.In(time.FixedZone("offset", 3600)) },
		"unknown runner":        func(_ *Grant, f *Facts) { f.Binding.RunnerID = "" },
		"unknown request":       func(_ *Grant, f *Facts) { f.Binding.RequestSHA256 = "" },
		"unknown runner recipe": func(_ *Grant, f *Facts) { f.Binding.RecipeSHA256 = "" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			grant, facts := reviewInputs()
			change(&grant, &facts)
			d, err := evaluator.Evaluate(t.Context(), grant, facts)
			var failure *contracts.Error
			if d.Allowed || d.Reason != ReasonInvalid || !errors.As(err, &failure) || failure.Code != contracts.CodeInvalid {
				t.Fatalf("invalid evidence did not fail closed: %+v %v", d, err)
			}
			verifyDecisionDigest(t, d)
		})
	}
	grant, facts := reviewInputs()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d, err := evaluator.Evaluate(ctx, grant, facts)
	if d.Allowed || d.Reason != ReasonUnavailable || !errors.Is(err, context.Canceled) ||
		!contracts.IsDigest(d.GrantSHA256) || !contracts.IsDigest(d.FactsSHA256) {
		t.Fatalf("cancelled evaluator did not fail closed: %+v %v", d, err)
	}
	verifyDecisionDigest(t, d)
	if e, err := New(ctx); e != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled policy preparation did not fail closed: %v", err)
	}
	unprepared := &Evaluator{}
	d, err = unprepared.Evaluate(t.Context(), grant, facts)
	if d.Allowed || d.Reason != ReasonUnavailable || err == nil {
		t.Fatalf("unprepared evaluator did not fail closed: %+v %v", d, err)
	}
}
