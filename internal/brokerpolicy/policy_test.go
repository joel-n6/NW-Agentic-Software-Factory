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
	"testing/synctest"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy/testfixture"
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
	state, anchor := filepath.Join(root, "state"), filepath.Join(root, "anchor")
	for _, path := range []string{state, anchor} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := Initialize(state, anchor, limit); err != nil {
		t.Fatal(err)
	}
	p, err := Open(t.Context(), state, anchor)
	if err != nil {
		t.Fatal(err)
	}
	return p, state
}

func fundedTask() *contracts.PublicTaskInput {
	const preimage = "print(42)\n"
	return &contracts.PublicTaskInput{
		Task: contracts.PublicFileTask{
			SchemaVersion: contracts.Version, File: "example.py", Instructions: "Add a test case for zero.",
			PreimageSHA256: contracts.SHA256([]byte(preimage)), CheckSHA256: contracts.SHA256([]byte("verifier plan")),
		},
		Preimage: preimage, Model: contracts.PublicTaskLunaModel, FundedPublicTask: true,
	}
}

func testGrant(t *testing.T, n byte, run string) (Grant, string, []byte) {
	t.Helper()
	grant, bearer, body, worker := prepareGrant(t, n, run, nil)
	worker.Start(t)
	return grant, bearer, body
}

func prepareGrant(t *testing.T, n byte, run string, task *contracts.PublicTaskInput) (Grant, string, []byte, testfixture.Worker) {
	t.Helper()
	raw := bytes.Repeat([]byte{n}, 32)
	bearer := base64.RawURLEncoding.EncodeToString(raw)
	body := testfixture.ClampBody(t)
	model := contracts.CodexSmokeModel
	launchID := "clamp"
	if task != nil {
		projection, canonical, _, err := spend.ReviewPublicTaskBodies(*task)
		if err != nil {
			t.Fatal(err)
		}
		body, model, launchID = canonical, projection.Binding.EffectiveModel(), "public-file"
	}
	now := time.Now().UTC().Truncate(time.Second)
	expiry := now.Add(5 * time.Minute)
	ref := contracts.LaunchRef{
		Scope: contracts.Scope{ProjectID: "project", RepositoryID: "repo", SourceID: "local"},
		Run:   contracts.RunRef{WorkflowID: "test-workflow", RunID: run}, StepID: "builder", AttemptID: "one", LaunchID: launchID,
	}
	worker := testfixture.Prepare(t, ref, task, now, expiry, nil)
	grant := Grant{
		SchemaVersion: 1, Launch: ref, Worker: worker.Binding, WorkerUID: uint32(os.Geteuid()), WorkerProfileSHA256: worker.Request.ProfileSHA256,
		WorkerLivenessAuthority: WorkerAuthorityControllerJournal,
		CredentialSHA256:        contracts.SHA256([]byte(bearer)), ConnectionSHA256: contracts.SHA256([]byte("synthetic connection")),
		PublicTask: task, NotBefore: now,
		ObservedModel: model, PeerIPv4: peer,
		Quote: spend.ReviewedQuote{
			SchemaVersion: 1, HostRouteSHA256: RouteSHA256(peer), TLSPeerPolicySHA256: TLSPolicySHA256(),
			ProjectedRequestSHA256: contracts.SHA256(body), PricingEvidenceSHA256: contracts.SHA256([]byte("reviewed prices")),
			Model: model, MaxInputTokens: spend.BrokerInputTokenLimit, MaxOutputTokens: contracts.ReviewedOutputTokenLimit,
			Dispatches: 1, InputMicroUSDPerMillion: 1, CacheWriteMicroUSDPerMillion: 1,
			OutputMicroUSDPerMillion: 1, ExpiresAt: expiry,
		},
	}
	return grant, bearer, body, worker
}

func nativeBody(t *testing.T, grant Grant) []byte {
	t.Helper()
	prompt := contracts.ReviewedClampPrompt
	if grant.PublicTask != nil {
		prompt = grant.PublicTask.Prompt()
	}
	raw, err := json.Marshal(map[string]any{
		"model": grant.Quote.Model, "stream": true, "input": []map[string]any{
			{"id": "runtime-tool", "type": "additional_tools", "role": "developer", "tools": []any{map[string]string{"type": "namespace"}}},
			{"id": "runtime-user", "type": "message", "role": "user",
				"content": []any{map[string]string{"type": "input_text", "text": prompt}}},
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
		bytes.Replace(body, []byte("100"), []byte("123"), 1),
		bytes.Replace(nativeBody(t, first), []byte(`"stream":true`), []byte(`"stream":true,"stream":true`), 1),
	} {
		if _, err := p.Authorize(t.Context(), uint32(os.Geteuid()), one, mismatched); !errors.Is(err, ErrDenied) {
			t.Fatalf("altered body should be denied, got %v", err)
		}
	}
	firstPermit, err := p.Authorize(t.Context(), uint32(os.Geteuid()), one, nativeBody(t, first))
	if err != nil || !bytes.Equal(firstPermit.Body, body) || !contracts.IsDigest(firstPermit.DispatchID) ||
		firstPermit.MaxInputTokens != spend.BrokerInputTokenLimit || firstPermit.PeerIPv4 != peer ||
		firstPermit.ObservedModel != first.ObservedModel || firstPermit.ConnectionSHA256 != first.ConnectionSHA256 {
		t.Fatalf("native request was not projected and reserved: %v", err)
	}

	reopened, err := Open(t.Context(), root, p.guardPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.ApprovePlan(t.Context(), []Grant{first, second, third}); err != nil {
		t.Fatalf("exact plan recovery: %v", err)
	}
	if _, err := reopened.Authorize(t.Context(), uint32(os.Geteuid()), one, body); !errors.Is(err, spend.ErrConsumed) {
		t.Fatalf("abandoned first dispatch can be replayed: %v", err)
	}
	secondPermit, err := reopened.Authorize(t.Context(), uint32(os.Geteuid()), two, body)
	if err != nil || secondPermit.DispatchID == firstPermit.DispatchID {
		t.Fatalf("second preapproved dispatch: %v", err)
	}
	if _, err := reopened.Authorize(t.Context(), uint32(os.Geteuid()), three, body); !errors.Is(err, spend.ErrExhausted) {
		t.Fatalf("aggregate cap allowed third dispatch: %v", err)
	}
	if err := Initialize(root, p.guardPath, 10*charge); !errors.Is(err, spend.ErrUnavailable) {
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
	reused := second
	reused.Launch.Run.RunID = "other-run"
	reused.CredentialSHA256 = first.CredentialSHA256
	for _, blocked := range []Grant{changed, reused} {
		if err := p.ApprovePlan(t.Context(), []Grant{second, blocked}); !errors.Is(err, spend.ErrConsumed) {
			t.Fatalf("conflicting plan unexpectedly accepted: %v", err)
		}
		if _, err := p.Authorize(t.Context(), uint32(os.Geteuid()), token, body); !errors.Is(err, ErrDenied) {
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
		func(g *Grant) { g.WorkerProfileSHA256 = lima.NativeProfileFor(true) },
		func(g *Grant) { g.Worker = testfixture.Worker{}.Binding },
	} {
		invalid := second
		mutate(&invalid)
		if err := p.ApprovePlan(t.Context(), []Grant{invalid}); !errors.Is(err, ErrDenied) {
			t.Fatalf("unapproved quote or route accepted: %v", err)
		}
	}
}

func TestBrokerRequiresExplicitWorkerLivenessAuthority(t *testing.T) {
	for _, test := range []struct{ name, authority string }{
		{"absent", ""},
		{"unsupported", "externally-attested"},
	} {
		t.Run(test.name, func(t *testing.T) {
			p, state := testPolicy(t, 2)
			approved, approvedBearer, body := testGrant(t, 1, "one")
			unacknowledged, unacknowledgedBearer, _ := testGrant(t, 2, "two")
			unacknowledged.WorkerLivenessAuthority = test.authority
			if err := p.ApprovePlan(t.Context(), []Grant{approved, unacknowledged}); !errors.Is(err, ErrDenied) {
				t.Fatalf("unacknowledged worker authority went through operator approval: %v", err)
			}
			if _, err := p.Authorize(t.Context(), approved.WorkerUID, approvedBearer, body); !errors.Is(err, ErrDenied) {
				t.Fatalf("rejected plan partially approved a separate grant: %v", err)
			}
			replaceApprovalSnapshot(t, p, []Grant{approved, unacknowledged})
			reopened, err := Open(t.Context(), state, p.guardPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := reopened.ApprovePlan(t.Context(), []Grant{unacknowledged}); !errors.Is(err, ErrDenied) {
				t.Fatalf("operator approval accepted a persisted grant without recognized authority: %v", err)
			}
			if _, err := reopened.Authorize(t.Context(), unacknowledged.WorkerUID, unacknowledgedBearer, body); !errors.Is(err, ErrDenied) {
				t.Fatalf("persisted grant without recognized authority authorized a dispatch: %v", err)
			}
			if _, err := reopened.Authorize(t.Context(), approved.WorkerUID, approvedBearer, body); err != nil {
				t.Fatalf("valid grant with explicit authority was not dispatchable: %v", err)
			}
		})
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

			var task *contracts.PublicTaskInput
			if test.model == contracts.PublicTaskLunaModel {
				task = fundedTask()
			}
			grant, bearer, body, worker := prepareGrant(t, 1, "one", task)
			grant.ObservedModel = test.observed
			worker.Start(t)
			err := p.ApprovePlan(t.Context(), []Grant{grant})
			if !test.allowed {
				if !errors.Is(err, ErrDenied) {
					t.Fatalf("unsupported label must be denied before publication: %v", err)
				}
				if _, err := p.Authorize(t.Context(), uint32(os.Geteuid()), bearer, body); !errors.Is(err, ErrDenied) {
					t.Fatalf("denied label still produced an approved grant: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			permit, err := p.Authorize(t.Context(), uint32(os.Geteuid()), bearer, body)
			if err != nil || permit.ObservedModel != test.observed {
				t.Fatalf("approval did not pin the accepted label: %v", err)
			}
		})
	}
}

func TestCancellationAndMissingObservationCannotSpend(t *testing.T) {
	const charge = 2
	p, _ := testPolicy(t, charge)
	missing, missingBearer, body, _ := prepareGrant(t, 1, "pending", nil)
	cancelled, cancelledBearer, _, stoppedWorker := prepareGrant(t, 2, "cancelled", nil)
	allowed, allowedBearer, _, runningWorker := prepareGrant(t, 3, "running", nil)
	if err := p.ApprovePlan(t.Context(), []Grant{missing, cancelled, allowed}); err != nil {
		t.Fatal(err)
	}
	stoppedWorker.Start(t)
	receipt, err := stoppedWorker.Service.Stop(t.Context(), cancelled.Launch)
	if err != nil || receipt.CancelRequestedAt == nil || receipt.State != contracts.LaunchCancelPending || !receipt.LeaseOccupied {
		t.Fatalf("expected a durable cancel fence despite missing remote proof: %+v, %v", receipt, err)
	}
	for _, bearer := range []string{missingBearer, cancelledBearer} {
		if _, err := p.Authorize(t.Context(), uint32(os.Geteuid()), bearer, body); !errors.Is(err, ErrDenied) {
			t.Fatalf("broker admitted a launch without live authority: %v", err)
		}
	}
	runningWorker.Start(t)
	if _, err := p.Authorize(t.Context(), uint32(os.Geteuid()), allowedBearer, body); err != nil {
		t.Fatalf("a denied launch consumed the remaining budget: %v", err)
	}
}

func TestDispatchRequiresExactJournalEvidenceAndNeverCreatesMissingLock(t *testing.T) {
	for _, name := range []string{"owner", "journal", "request", "receipt", "lock"} {
		t.Run(name, func(t *testing.T) {
			p, _ := testPolicy(t, 10_000)
			grant, bearer, body, worker := prepareGrant(t, 1, "one", nil)
			worker.Start(t)
			var removed string
			switch name {
			case "owner":
				grant.WorkerUID++
			case "journal":
				grant.Worker.JournalSHA256 = contracts.SHA256([]byte("different journal directory"))
			case "request":
				grant.Worker.RequestSHA256 = contracts.SHA256([]byte("different reviewed request"))
			default:
				pattern := "receipt.json"
				if name == "lock" {
					pattern = "lock"
				}
				matches, err := filepath.Glob(filepath.Join(grant.Worker.StateRoot, "*", pattern))
				if err != nil || len(matches) != 1 {
					t.Fatalf("missing disposable journal fixture: %v", err)
				}
				removed = matches[0]
				if err := os.Remove(removed); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.ApprovePlan(t.Context(), []Grant{grant}); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Authorize(t.Context(), grant.WorkerUID, bearer, body); !errors.Is(err, ErrDenied) {
				t.Fatalf("broker admitted incorrect or missing evidence: %v", err)
			}
			if removed != "" {
				if _, err := os.Lstat(removed); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("broker changed the controller journal: %v", err)
				}
			}
		})
	}
}

func TestDedicatedBrokerRejectsUnenrolledController(t *testing.T) {
	p, path := testPolicy(t, 10_000)
	grant, bearer, body := testGrant(t, 1, "one")
	inspectACL := func(*os.File) bool { return false }
	controller := uint32(os.Geteuid()) + 1
	dedicated, err := OpenDedicated(t.Context(), path, p.guardPath, controller, inspectACL, inspectACL)
	if err != nil {
		t.Fatal(err)
	}
	if !dedicated.controllerAllowed(controller) {
		t.Fatal("dedicated policy refused its enrolled controller")
	}
	foreign := grant
	foreign.WorkerUID = controller + 1
	if err := dedicated.ApprovePlan(t.Context(), []Grant{foreign}); !errors.Is(err, ErrDenied) {
		t.Fatalf("dedicated policy accepted a different controller: %v", err)
	}
	if err := dedicated.CloseUndispatchedForController(t.Context(), foreign.WorkerUID, foreign.Launch); !errors.Is(err, ErrDenied) {
		t.Fatalf("dedicated policy accepted closure from a different controller: %v", err)
	}
	if err := dedicated.ApprovePlan(t.Context(), []Grant{grant}); !errors.Is(err, ErrDenied) {
		t.Fatalf("dedicated policy accepted its own UID: %v", err)
	}
	if err := p.ApprovePlan(t.Context(), []Grant{grant}); err != nil {
		t.Fatal(err)
	}
	if _, err := dedicated.Authorize(t.Context(), uint32(os.Geteuid()), bearer, body); !errors.Is(err, ErrDenied) {
		t.Fatalf("serving broker accepted a preexisting same-UID grant: %v", err)
	}
	if _, err := OpenDedicated(t.Context(), path, p.guardPath, controller, inspectACL, inspectACL); !errors.Is(err, spend.ErrUnavailable) {
		t.Fatalf("dedicated broker reopened a same-UID approval: %v", err)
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
			_, err := p.Authorize(t.Context(), uint32(os.Geteuid()), bearer, body)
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

func TestWaitingWorkerDoesNotBlockIndependentDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := testPolicy(t, 4)
		first, firstBearer, body := testGrant(t, 1, "one")
		second, secondBearer, _ := testGrant(t, 2, "two")
		if err := p.ApprovePlan(t.Context(), []Grant{first}); err != nil {
			t.Fatal(err)
		}
		release := holdWorkerLock(t, first)
		defer release()
		awaiting := waitForAuthorization(t, p, firstBearer, body)
		if err := p.ApprovePlan(t.Context(), []Grant{second}); err != nil {
			t.Fatalf("waiting worker blocked a separate approval: %v", err)
		}
		if _, err := p.Authorize(t.Context(), uint32(os.Geteuid()), secondBearer, body); err != nil {
			t.Fatalf("independent running worker could not reserve: %v", err)
		}
		release()
		if err := <-awaiting; err != nil {
			t.Fatalf("first worker did not resume after its step lock was released: %v", err)
		}
	})
}

func TestLaunchBearerCannotMoveBetweenApprovedControllers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := testPolicy(t, 2)
		owner, bearer, body := testGrant(t, 1, "one")
		other, _, _ := testGrant(t, 2, "two")
		other.WorkerUID = owner.WorkerUID + 1
		if err := p.ApprovePlan(t.Context(), []Grant{owner, other}); err != nil {
			t.Fatal(err)
		}
		release := holdWorkerLock(t, owner)
		defer release()
		refused := make(chan error, 1)
		go func() {
			_, err := p.Authorize(t.Context(), other.WorkerUID, bearer, body)
			refused <- err
		}()
		synctest.Wait()
		select {
		case err := <-refused:
			if !errors.Is(err, ErrDenied) {
				t.Fatalf("different controller received authority: %v", err)
			}
		default:
			t.Fatal("different controller entered the owner's worker journal")
		}
		if _, err := p.Authorize(t.Context(), 0, bearer, body); !errors.Is(err, ErrDenied) {
			t.Fatalf("authorization accepted an absent or root peer UID: %v", err)
		}
		release()
		if _, err := p.Authorize(t.Context(), owner.WorkerUID, bearer, body); err != nil {
			t.Fatalf("the denial consumed the matching controller's reservation: %v", err)
		}
	})
}

func TestGrantIsRecheckedAfterWaitingForWorker(t *testing.T) {
	for _, test := range []struct {
		name string
		want error
	}{
		{"restored approval snapshot", errCheckpoint},
		{"changed grant under current checkpoint", ErrDenied},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, state := testPolicy(t, 4)
				first, bearer, body := testGrant(t, 1, "one")
				second, _, _ := testGrant(t, 2, "two")
				if err := p.ApprovePlan(t.Context(), []Grant{first}); err != nil {
					t.Fatal(err)
				}
				older := saveState(t, state)
				if err := p.ApprovePlan(t.Context(), []Grant{second}); err != nil {
					t.Fatal(err)
				}
				before, err := spend.BrokerLedgerDigest(t.Context(), state, p.config.Pool, p.config.stateDirectory())
				if err != nil {
					t.Fatal(err)
				}
				release := holdWorkerLock(t, first)
				defer release()
				awaiting := waitForAuthorization(t, p, bearer, body)
				if errors.Is(test.want, errCheckpoint) {
					older.restore(t, state)
				} else {
					// Test an exact selected-grant change even when the
					// new approval snapshot and checkpoint agree.
					first.ObservedModel = first.Quote.Model + "-2026-11-20"
					replaceApprovalSnapshot(t, p, []Grant{first, second})
				}
				release()
				if err := <-awaiting; !errors.Is(err, test.want) {
					t.Fatalf("dispatch accepted stale authority: %v", err)
				}
				after, err := spend.BrokerLedgerDigest(t.Context(), state, p.config.Pool, p.config.stateDirectory())
				if err != nil || before != after {
					t.Fatalf("rejected dispatch consumed budget: %v", err)
				}
			})
		})
	}
}

func holdWorkerLock(t *testing.T, grant Grant) func() {
	t.Helper()
	locked, unlock := make(chan struct{}), make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- grant.Worker.WithBrokerDispatch(t.Context(), grant.WorkerUID, grant.Launch, grant.WorkerProfileSHA256,
			grant.Quote.ExpiresAt, nil, nil, func() error {
				close(locked)
				<-unlock
				return nil
			})
	}()
	select {
	case <-locked:
	case err := <-finished:
		t.Fatalf("could not hold the disposable worker journal lock: %v", err)
	}
	return sync.OnceFunc(func() {
		close(unlock)
		if err := <-finished; err != nil {
			t.Error(err)
		}
	})
}

func waitForAuthorization(t *testing.T, p *Policy, bearer string, body []byte) <-chan error {
	t.Helper()
	result := make(chan error, 1)
	go func() {
		_, err := p.Authorize(t.Context(), uint32(os.Geteuid()), bearer, body)
		result <- err
	}()
	synctest.Wait()
	select {
	case err := <-result:
		t.Fatalf("authorization did not wait for its worker's journal lock: %v", err)
	default:
	}
	return result
}

func replaceApprovalSnapshot(t *testing.T, p *Policy, approved []Grant) {
	t.Helper()
	root, err := p.open()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	anchor, err := openGuard(t.Context(), p.guardPath, p.config, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer anchor.close()
	raw, err := encodeState(approved)
	if err != nil {
		t.Fatal(err)
	}
	if err := anchor.advanceApprovals(contracts.SHA256(raw)); err != nil {
		t.Fatal(err)
	}
	if err := publishStateBytes(root, approvalsName, raw, false); err != nil {
		t.Fatal(err)
	}
}

func TestCopiedConfigurationCannotOpenFreshLedger(t *testing.T) {
	_, source := testPolicy(t, 10_000)
	targetPolicy, target := testPolicy(t, 10_000)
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
	if _, err := Open(context.Background(), target, targetPolicy.guardPath); !errors.Is(err, errCheckpoint) {
		t.Fatalf("copied budget identity accepted: %v", err)
	}
}
