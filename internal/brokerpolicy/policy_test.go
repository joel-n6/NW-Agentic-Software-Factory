package brokerpolicy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

const peer = "8.8.8.8"

func testPolicy(t *testing.T, limit int64) (*Policy, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Initialize(root, limit); err != nil {
		t.Fatal(err)
	}
	p, err := Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	return p, root
}

func testGrant(t *testing.T, n byte, run string) (Grant, string, []byte) {
	t.Helper()
	raw := bytes.Repeat([]byte{n}, 32)
	bearer := base64.RawURLEncoding.EncodeToString(raw)
	const preimage = "print(42)\n"
	task := contracts.PublicTaskInput{
		Task: contracts.PublicFileTask{
			SchemaVersion: contracts.Version, File: "example.py", Instructions: "Add a test case for zero.",
			PreimageSHA256: contracts.SHA256([]byte(preimage)), CheckSHA256: contracts.SHA256([]byte("verifier plan")),
		},
		Preimage: preimage,
	}
	projected, body, _, err := spend.ReviewPublicTaskBodies(task)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	grant := Grant{
		SchemaVersion: 1,
		Launch: contracts.LaunchRef{
			Scope: contracts.Scope{ProjectID: "project", RepositoryID: "repo", SourceID: "local"},
			Run:   contracts.RunRef{WorkflowID: "test-workflow", RunID: run}, StepID: "builder", AttemptID: "one", LaunchID: "public-file",
		},
		CredentialSHA256: contracts.SHA256([]byte(bearer)), ConnectionSHA256: contracts.SHA256([]byte("synthetic connection")),
		PublicTask: &task, NotBefore: now,
		ObservedModel: contracts.CodexSmokeModel, PeerIPv4: peer,
		Quote: spend.ReviewedQuote{
			SchemaVersion: 1, HostRouteSHA256: RouteSHA256(peer), TLSPeerPolicySHA256: TLSPolicySHA256(),
			ProjectedRequestSHA256: projected.RequestSHA256, PricingEvidenceSHA256: contracts.SHA256([]byte("reviewed prices")),
			Model: contracts.CodexSmokeModel, MaxInputTokens: spend.BrokerInputTokenLimit, MaxOutputTokens: contracts.ReviewedOutputTokenLimit,
			Dispatches: 1, InputMicroUSDPerMillion: 1, CacheWriteMicroUSDPerMillion: 1,
			OutputMicroUSDPerMillion: 1, ExpiresAt: now.Add(5 * time.Minute),
		},
	}
	return grant, bearer, body
}

func nativeBody(t *testing.T, grant Grant) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"model": grant.Quote.Model, "stream": true, "input": []map[string]any{
			{"id": "runtime-tool", "type": "additional_tools", "role": "developer", "tools": []any{map[string]string{"type": "namespace"}}},
			{"id": "runtime-user", "type": "message", "role": "user",
				"content": []any{map[string]string{"type": "input_text", "text": grant.PublicTask.Prompt()}}},
		},
		"tool_choice": "none", "parallel_tool_calls": false, "reasoning": nil, "store": false,
		"include": []string{}, "prompt_cache_key": "fixture", "text": nil, "client_metadata": nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestPreapprovedRunsRemainWithinAggregateCapAcrossReopen(t *testing.T) {
	const charge = 2
	p, root := testPolicy(t, 2*charge)
	first, one, body := testGrant(t, 1, "one")
	second, two, _ := testGrant(t, 2, "two")
	third, three, _ := testGrant(t, 3, "three")
	if err := p.ApprovePlan(t.Context(), []Grant{first, second, third}); err != nil {
		t.Fatal(err)
	}

	for _, mismatched := range [][]byte{
		bytes.Replace(body, []byte("zero"), []byte("one"), 1),
		bytes.Replace(nativeBody(t, first), []byte(`"stream":true`), []byte(`"stream":true,"stream":true`), 1),
	} {
		if _, err := p.Authorize(t.Context(), one, mismatched); !errors.Is(err, ErrDenied) {
			t.Fatalf("altered body should be denied, got %v", err)
		}
	}
	firstPermit, err := p.Authorize(t.Context(), one, nativeBody(t, first))
	if err != nil || !bytes.Equal(firstPermit.Body, body) || !contracts.IsDigest(firstPermit.DispatchID) ||
		firstPermit.MaxInputTokens != spend.BrokerInputTokenLimit || firstPermit.PeerIPv4 != peer ||
		firstPermit.ObservedModel != first.ObservedModel || firstPermit.ConnectionSHA256 != first.ConnectionSHA256 {
		t.Fatalf("native request was not projected and reserved: %v", err)
	}

	reopened, err := Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.ApprovePlan(t.Context(), []Grant{first, second, third}); err != nil {
		t.Fatalf("exact plan recovery: %v", err)
	}
	if _, err := reopened.Authorize(t.Context(), one, body); !errors.Is(err, spend.ErrConsumed) {
		t.Fatalf("abandoned first dispatch can be replayed: %v", err)
	}
	secondPermit, err := reopened.Authorize(t.Context(), two, body)
	if err != nil || secondPermit.DispatchID == firstPermit.DispatchID {
		t.Fatalf("second preapproved dispatch: %v", err)
	}
	if _, err := reopened.Authorize(t.Context(), three, body); !errors.Is(err, spend.ErrExhausted) {
		t.Fatalf("aggregate cap allowed third dispatch: %v", err)
	}
	if err := Initialize(root, 10*charge); !errors.Is(err, spend.ErrUnavailable) {
		t.Fatalf("initialized over held spend: %v", err)
	}
}

func TestPlanConflictDoesNotPublishAnyNewGrant(t *testing.T) {
	p, _ := testPolicy(t, 10_000)
	first, _, _ := testGrant(t, 1, "one")
	second, token, body := testGrant(t, 2, "two")
	if err := p.ApprovePlan(t.Context(), []Grant{first}); err != nil {
		t.Fatal(err)
	}
	changed := first
	changed.ObservedModel = changed.Quote.Model + "-2026-12-03"
	for _, blocked := range []Grant{changed, {
		SchemaVersion: first.SchemaVersion, Launch: second.Launch, CredentialSHA256: first.CredentialSHA256,
	}} {
		if err := p.ApprovePlan(t.Context(), []Grant{second, blocked}); !errors.Is(err, spend.ErrConsumed) {
			t.Fatalf("conflicting plan unexpectedly accepted: %v", err)
		}
		if _, err := p.Authorize(t.Context(), token, body); !errors.Is(err, ErrDenied) {
			t.Fatalf("plan conflict partially approved a new grant: %v", err)
		}
	}
	for _, mutate := range []func(*Grant){
		func(g *Grant) { g.PeerIPv4 = "192.168.1.1"; g.Quote.HostRouteSHA256 = RouteSHA256(g.PeerIPv4) },
		func(g *Grant) { g.Quote.TLSPeerPolicySHA256 = contracts.SHA256([]byte("other trust")) },
		func(g *Grant) { g.Quote.ExpiresAt = time.Now().UTC().Add(-time.Minute) },
		func(g *Grant) { g.Quote.MaxOutputTokens++ },
		func(g *Grant) { g.Quote.MaxInputTokens-- },
		func(g *Grant) { g.ObservedModel = "other-model" },
		func(g *Grant) { g.ConnectionSHA256 = "" },
	} {
		invalid := second
		mutate(&invalid)
		if err := p.ApprovePlan(t.Context(), []Grant{invalid}); !errors.Is(err, ErrDenied) {
			t.Fatalf("unapproved quote or route accepted: %v", err)
		}
	}
}

func TestBrokerApprovalUsesWorkerModelLabels(t *testing.T) {
	for _, test := range []struct {
		label    string
		model    string
		observed string
		allowed  bool
	}{
		{"Sol alias", contracts.CodexSmokeModel, contracts.CodexSmokeModel, true},
		{"Sol dated", contracts.CodexSmokeModel, contracts.CodexSmokeModel + "-2026-11-20", true},
		{"Sol invalid date", contracts.CodexSmokeModel, contracts.CodexSmokeModel + "-2026-02-30", false},
		{"Luna alias", contracts.PublicTaskLunaModel, contracts.PublicTaskLunaModel, true},
		{"Luna dated", contracts.PublicTaskLunaModel, contracts.PublicTaskLunaModel + "-2026-11-20", false},
		{"different model", contracts.PublicTaskLunaModel, contracts.CodexSmokeModel, false},
	} {
		t.Run(test.label, func(t *testing.T) {
			p, _ := testPolicy(t, 10_000)
			grant, bearer, body := testGrant(t, 1, "one")
			grant.ObservedModel = test.observed
			if test.model == contracts.PublicTaskLunaModel {
				grant.PublicTask.Model = test.model
				grant.PublicTask.FundedPublicTask = true
				projection, canonical, _, err := spend.ReviewPublicTaskBodies(*grant.PublicTask)
				if err != nil {
					t.Fatal(err)
				}
				grant.Quote.Model = test.model
				grant.Quote.ProjectedRequestSHA256 = projection.RequestSHA256
				body = canonical
			}
			err := p.ApprovePlan(t.Context(), []Grant{grant})
			if !test.allowed {
				if !errors.Is(err, ErrDenied) {
					t.Fatalf("unsupported label must be denied before publication: %v", err)
				}
				if _, err := p.Authorize(t.Context(), bearer, body); !errors.Is(err, ErrDenied) {
					t.Fatalf("denied label still produced an approved grant: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			permit, err := p.Authorize(t.Context(), bearer, body)
			if err != nil || permit.ObservedModel != test.observed {
				t.Fatalf("approval did not pin the accepted label: %v", err)
			}
		})
	}
}

func TestConcurrentDispatchesConsumeOneGrant(t *testing.T) {
	p, _ := testPolicy(t, 10_000)
	grant, bearer, body := testGrant(t, 1, "one")
	if err := p.ApprovePlan(t.Context(), []Grant{grant}); err != nil {
		t.Fatal(err)
	}
	const requests = 12
	results := make(chan error, requests)
	var all sync.WaitGroup
	for range requests {
		all.Go(func() {
			_, err := p.Authorize(t.Context(), bearer, body)
			results <- err
		})
	}
	all.Wait()
	close(results)
	passes := 0
	for err := range results {
		if err == nil {
			passes++
		} else if !errors.Is(err, spend.ErrConsumed) {
			t.Fatalf("unexpected competing request result: %v", err)
		}
	}
	if passes != 1 {
		t.Fatalf("one durable permit, got %d", passes)
	}
}

func TestCopiedConfigurationCannotOpenFreshLedger(t *testing.T) {
	_, source := testPolicy(t, 10_000)
	_, target := testPolicy(t, 10_000)
	for _, name := range []string{configName, approvalsName, "reservations.json"} {
		raw, err := os.ReadFile(filepath.Join(source, name))
		if err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(target, name)
		if err := os.Remove(dest); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(source, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, raw, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Open(context.Background(), target); !errors.Is(err, spend.ErrUnavailable) {
		t.Fatalf("copied budget identity accepted: %v", err)
	}
}
