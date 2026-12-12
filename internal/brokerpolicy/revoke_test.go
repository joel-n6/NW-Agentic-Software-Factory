package brokerpolicy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

func TestCloseUndispatchedForController(t *testing.T) {
	p, state := testPolicy(t, 4)
	foreign, foreignBearer, body := testGrant(t, 1, "one")
	unapproved, unapprovedBearer, _ := testGrant(t, 2, "two")
	toClose, closeBearer, _ := testGrant(t, 3, "three")
	if err := p.ApprovePlan(t.Context(), []Grant{foreign, toClose}); err != nil {
		t.Fatal(err)
	}
	saved := saveState(t, state)
	before := readClosureCheckpoint(t, p)
	ledgerBefore, err := spend.BrokerLedgerDigest(t.Context(), state, p.config.Pool, p.config.stateDirectory())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.CloseUndispatchedForController(t.Context(), 0, unapproved.Launch); !errors.Is(err, ErrDenied) {
		t.Fatalf("unidentified controller received acknowledgment: %v", err)
	}
	for _, item := range []struct {
		uid uint32
		ref contracts.LaunchRef
	}{{foreign.WorkerUID + 1, foreign.Launch}, {unapproved.WorkerUID, unapproved.Launch}} {
		if err := p.RevokeForController(t.Context(), item.uid, item.ref); !errors.Is(err, ErrDenied) {
			t.Fatalf("strict revoke disclosed an unowned approval: %v", err)
		}
		if err := p.CloseUndispatchedForController(t.Context(), item.uid, item.ref); err != nil {
			t.Fatalf("close did not acknowledge that the caller had no approval: %v", err)
		}
	}
	after := readClosureCheckpoint(t, p)
	if len(after.ClosedLaunchesByUID) != 2 {
		t.Fatalf("expected durable closure evidence for exactly two controllers: %v", after.ClosedLaunchesByUID)
	}
	after.ClosedLaunchesByUID = before.ClosedLaunchesByUID
	if !reflect.DeepEqual(before, after) {
		t.Fatal("prefunding closures changed checkpoint outside their dedicated index")
	}
	ledgerAfter, err := spend.BrokerLedgerDigest(t.Context(), state, p.config.Pool, p.config.stateDirectory())
	if err != nil || ledgerBefore != ledgerAfter {
		t.Fatalf("closing absent or foreign grants changed spending state: %v", err)
	}
	saved.restore(t, state)
	for range 2 {
		if err := p.CloseUndispatchedForController(t.Context(), toClose.WorkerUID, toClose.Launch); err != nil {
			t.Fatalf("could not close matching approved launch: %v", err)
		}
	}
	if _, err := p.Authorize(t.Context(), toClose.WorkerUID, closeBearer, body); !errors.Is(err, ErrRevoked) {
		t.Fatalf("running broker reopened closed authority: %v", err)
	}
	reopened, err := Open(t.Context(), state, p.guardPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Authorize(t.Context(), toClose.WorkerUID, closeBearer, body); !errors.Is(err, ErrRevoked) {
		t.Fatalf("restarted broker reopened closed authority: %v", err)
	}
	if err := reopened.ApprovePlan(t.Context(), []Grant{unapproved}); !errors.Is(err, ErrRevoked) {
		t.Fatalf("state restore and restart reopened a prefunding closure: %v", err)
	}
	if _, err := reopened.Authorize(t.Context(), foreign.WorkerUID, foreignBearer, body); err != nil {
		t.Fatalf("foreign close changed valid launch authority: %v", err)
	}
	if _, err := reopened.Authorize(t.Context(), unapproved.WorkerUID, unapprovedBearer, body); !errors.Is(err, ErrDenied) {
		t.Fatalf("closed preapproval produced a dispatch: %v", err)
	}
}

func readClosureCheckpoint(t *testing.T, p *Policy) checkpoint {
	t.Helper()
	anchor, err := openGuard(t.Context(), p.guardPath, p.config, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer anchor.close()
	return anchor.state
}

func TestPrefundingClosureQuotaDoesNotSharePaidOrForeignCapacity(t *testing.T) {
	p, _ := testPolicy(t, 2)
	toClose, closedBearer, body := testGrant(t, 1, "one")
	independent, independentBearer, _ := testGrant(t, 2, "two")
	ref := toClose.Launch
	for i := range maxUnfundedClosures {
		ref.Run.RunID = "unfunded-" + strconv.Itoa(i)
		if err := p.CloseUndispatchedForController(t.Context(), toClose.WorkerUID, ref); err != nil {
			t.Fatalf("record closure %d: %v", i, err)
		}
	}
	if err := p.CloseUndispatchedForController(t.Context(), toClose.WorkerUID, ref); err != nil {
		t.Fatalf("idempotent call at capacity: %v", err)
	}
	ref.Run.RunID = "beyond-limit"
	if err := p.CloseUndispatchedForController(t.Context(), toClose.WorkerUID, ref); !errors.Is(err, spend.ErrExhausted) {
		t.Fatalf("expected per-controller quota: %v", err)
	}
	if err := p.CloseUndispatchedForController(t.Context(), toClose.WorkerUID+1, ref); err != nil {
		t.Fatalf("one controller exhausted the other controller's capacity: %v", err)
	}
	if err := p.ApprovePlan(t.Context(), []Grant{toClose, independent}); err != nil {
		t.Fatalf("prefunding quota exhausted paid approval slots: %v", err)
	}
	if err := p.CloseUndispatchedForController(t.Context(), toClose.WorkerUID, toClose.Launch); err != nil {
		t.Fatalf("prefunding quota exhausted protected grant revocations: %v", err)
	}
	if _, err := p.Authorize(t.Context(), toClose.WorkerUID, closedBearer, body); !errors.Is(err, ErrRevoked) {
		t.Fatalf("approved grant remained dispatchable after closing it at capacity: %v", err)
	}
	if _, err := p.Authorize(t.Context(), independent.WorkerUID, independentBearer, body); err != nil {
		t.Fatalf("prefunding closures reduced the spending cap: %v", err)
	}
}

func TestPartialOrRolledBackPrefundingClosureFailsClosedForItsUID(t *testing.T) {
	for _, scenario := range []string{"missing-records", "unpinned-records", "truncated", "stale", "extra-link"} {
		t.Run(scenario, func(t *testing.T) {
			p, state := testPolicy(t, 2)
			approved, bearer, body := testGrant(t, 1, "one")
			first, _, _ := testGrant(t, 2, "two")
			latest, _, _ := testGrant(t, 3, "three")
			if err := p.ApprovePlan(t.Context(), []Grant{approved}); err != nil {
				t.Fatal(err)
			}
			key := closureUIDKey(approved.WorkerUID)
			dir := filepath.Join(p.guardPath, ClosedLaunchDirectory)
			recordsPath := filepath.Join(dir, key+".json")
			if err := p.CloseUndispatchedForController(t.Context(), approved.WorkerUID, first.Launch); err != nil {
				t.Fatal(err)
			}
			staleRecords, err := os.ReadFile(recordsPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.CloseUndispatchedForController(t.Context(), approved.WorkerUID, latest.Launch); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "missing-records":
				err = os.Remove(recordsPath)
			case "unpinned-records":
				anchor, openErr := openGuard(t.Context(), p.guardPath, p.config, nil)
				if openErr != nil {
					t.Fatal(openErr)
				}
				delete(anchor.state.ClosedLaunchesByUID, key)
				err = publish(anchor.root, guardName, anchor.state, false)
				anchor.close()
			case "truncated", "stale":
				if scenario == "truncated" {
					staleRecords = staleRecords[:len(staleRecords)/2]
				}
				if err := os.Remove(recordsPath); err != nil {
					t.Fatal(err)
				}
				err = os.WriteFile(recordsPath, staleRecords, 0o400)
			case "extra-link":
				err = os.Link(recordsPath, filepath.Join(dir, "unexpected-link"))
			}
			if err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(t.Context(), state, p.guardPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := reopened.CloseUndispatchedForController(t.Context(), approved.WorkerUID, latest.Launch); !errors.Is(err, spend.ErrUnavailable) {
				t.Fatalf("corrupted sidecar received a durable acknowledgment: %v", err)
			}
			if err := reopened.ApprovePlan(t.Context(), []Grant{latest}); !errors.Is(err, spend.ErrUnavailable) {
				t.Fatalf("corrupted sidecar re-enabled prefunding approval: %v", err)
			}
			if _, err := reopened.Authorize(t.Context(), approved.WorkerUID, bearer, body); !errors.Is(err, spend.ErrUnavailable) {
				t.Fatalf("corrupted sidecar allowed dispatch for the affected UID: %v", err)
			}
			if err := reopened.CloseUndispatchedForController(t.Context(), approved.WorkerUID+1, latest.Launch); err != nil {
				t.Fatalf("corruption denied independent controller closure: %v", err)
			}
			if err := reopened.CloseUndispatchedForController(t.Context(), approved.WorkerUID, approved.Launch); err != nil {
				t.Fatalf("corruption denied closure of a protected approved grant: %v", err)
			}
		})
	}
}

func TestPrefundingClosureIndexFullKeepsPaidAndIndexedOperationsAvailable(t *testing.T) {
	p, _ := testPolicy(t, 2)
	approved, bearer, body := testGrant(t, 1, "one")
	other, otherBearer, _ := testGrant(t, 2, "two")
	unindexed, _, _ := testGrant(t, 3, "three")
	unindexed.WorkerUID = approved.WorkerUID + 1
	indexed := approved.Launch
	indexed.Run.RunID = "existing-index"
	if err := p.CloseUndispatchedForController(t.Context(), approved.WorkerUID, indexed); err != nil {
		t.Fatal(err)
	}
	anchor, err := openGuard(t.Context(), p.guardPath, p.config, nil)
	if err != nil {
		t.Fatal(err)
	}
	for uid := uint32(1); len(anchor.state.ClosedLaunchesByUID) < maxClosureUIDs; uid++ {
		if uid != approved.WorkerUID && uid != approved.WorkerUID+1 {
			anchor.state.ClosedLaunchesByUID[closureUIDKey(uid)] = contracts.SHA256([]byte("synthetic checkpoint capacity"))
		}
	}
	err = publish(anchor.root, guardName, anchor.state, false)
	anchor.close()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.CloseUndispatchedForController(t.Context(), approved.WorkerUID+1, indexed); !errors.Is(err, spend.ErrExhausted) {
		t.Fatalf("expected UID index quota: %v", err)
	}
	indexed.Run.RunID = "existing-index-second-launch"
	if err := p.CloseUndispatchedForController(t.Context(), approved.WorkerUID, indexed); err != nil {
		t.Fatalf("full index stopped an already indexed controller: %v", err)
	}
	if err := p.ApprovePlan(t.Context(), []Grant{approved, other, unindexed}); err != nil {
		t.Fatalf("full index stopped paid approval: %v", err)
	}
	if err := p.CloseUndispatchedForController(t.Context(), approved.WorkerUID, approved.Launch); err != nil {
		t.Fatalf("full index stopped durable approved closure: %v", err)
	}
	if _, err := p.Authorize(t.Context(), approved.WorkerUID, bearer, body); !errors.Is(err, ErrRevoked) {
		t.Fatalf("approved grant stayed dispatchable at full index: %v", err)
	}
	if _, err := p.Authorize(t.Context(), other.WorkerUID, otherBearer, body); err != nil {
		t.Fatalf("full index blocked an unrelated paid dispatch: %v", err)
	}
	if err := p.CloseUndispatchedForController(t.Context(), unindexed.WorkerUID, unindexed.Launch); err != nil {
		t.Fatalf("full index stopped an approved closure for an unindexed UID: %v", err)
	}
}

func TestMissingOrRecreatedClosureDirectoryStopsAnInitializedBroker(t *testing.T) {
	p, state := testPolicy(t, 2)
	dir := filepath.Join(p.guardPath, ClosedLaunchDirectory)
	if err := os.Rename(dir, dir+".retired"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := Open(t.Context(), state, p.guardPath); !errors.Is(err, errCheckpoint) {
			t.Fatalf("started broker without original closure guard: %v", err)
		}
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestConcurrentApprovalAndPrefundingCloseCannotLeaveDispatchAuthority(t *testing.T) {
	p, state := testPolicy(t, 2)
	grant, bearer, body := testGrant(t, 1, "one")
	start := make(chan struct{})
	closed := make(chan error, 1)
	approved := make(chan error, 1)
	go func() {
		<-start
		closed <- p.CloseUndispatchedForController(t.Context(), grant.WorkerUID, grant.Launch)
	}()
	go func() {
		<-start
		approved <- p.ApprovePlan(t.Context(), []Grant{grant})
	}()
	close(start)
	if err := <-closed; err != nil {
		t.Fatalf("closure was not acknowledged: %v", err)
	}
	if err := <-approved; err != nil && !errors.Is(err, ErrRevoked) {
		t.Fatalf("concurrent approval had an unexpected outcome: %v", err)
	}
	reopened, err := Open(t.Context(), state, p.guardPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Authorize(t.Context(), grant.WorkerUID, bearer, body); !errors.Is(err, ErrRevoked) && !errors.Is(err, ErrDenied) {
		t.Fatalf("concurrent approval retained authority after closure: %v", err)
	}
	if err := reopened.ApprovePlan(t.Context(), []Grant{grant}); !errors.Is(err, ErrRevoked) {
		t.Fatalf("restart enabled fresh approval after closure: %v", err)
	}
}

func TestBrokerRevocationSurvivesRestoredRunningWorker(t *testing.T) {
	p, state := testPolicy(t, 2)
	first, firstBearer, body, worker := prepareGrant(t, 1, "one", nil)
	second, secondBearer, _ := testGrant(t, 2, "two")
	worker.Start(t)
	if err := p.ApprovePlan(t.Context(), []Grant{first, second}); err != nil {
		t.Fatal(err)
	}
	journals, err := filepath.Glob(filepath.Join(first.Worker.StateRoot, "*", "receipt.json"))
	if err != nil || len(journals) != 1 {
		t.Fatalf("could not locate disposable worker step: %v", err)
	}
	step := filepath.Dir(journals[0])
	before := saveState(t, step)
	for _, uid := range []uint32{0, first.WorkerUID + 1} {
		if err := p.RevokeForController(t.Context(), uid, first.Launch); !errors.Is(err, ErrDenied) {
			t.Fatalf("unauthorized UID obtained acknowledgment: %v", err)
		}
	}
	for range 2 {
		if err := p.RevokeForController(t.Context(), first.WorkerUID, first.Launch); err != nil {
			t.Fatalf("could not durably revoke the approved launch: %v", err)
		}
	}
	receipt, err := worker.Service.Stop(t.Context(), first.Launch)
	if err != nil || receipt.CancelRequestedAt == nil {
		t.Fatalf("expected a durable worker cancellation: %v", err)
	}
	before.restore(t, step)
	// Confirm that the restored receipt alone looks running and authorized.
	if err := first.Worker.WithBrokerDispatch(t.Context(), first.WorkerUID, first.Launch, first.WorkerProfileSHA256,
		first.Quote.ExpiresAt, nil, nil, func() error { return nil }); err != nil {
		t.Fatalf("restored worker journal did not recreate the positive control: %v", err)
	}
	if _, err := p.Authorize(t.Context(), first.WorkerUID, firstBearer, body); !errors.Is(err, ErrRevoked) {
		t.Fatalf("running broker honored the restored receipt: %v", err)
	}
	reopened, err := Open(t.Context(), state, p.guardPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Authorize(t.Context(), first.WorkerUID, firstBearer, body); !errors.Is(err, ErrRevoked) {
		t.Fatalf("restart reopened the revoked launch: %v", err)
	}
	for _, pin := range []string{first.CredentialSHA256, contracts.SHA256([]byte("replacement test bearer"))} {
		first.CredentialSHA256 = pin
		if err := reopened.ApprovePlan(t.Context(), []Grant{first}); !errors.Is(err, ErrRevoked) {
			t.Fatalf("approval replay or replacement reopened the revoked launch: %v", err)
		}
	}
	if _, err := reopened.Authorize(t.Context(), second.WorkerUID, secondBearer, body); err != nil {
		t.Fatalf("revocation spent funds or blocked unrelated work: %v", err)
	}
}

func TestRevocationWinningWhileDispatchWaitsPreventsReservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := testPolicy(t, 2)
		first, bearer, body := testGrant(t, 1, "one")
		second, secondBearer, _ := testGrant(t, 2, "two")
		if err := p.ApprovePlan(t.Context(), []Grant{first, second}); err != nil {
			t.Fatal(err)
		}
		release := holdWorkerLock(t, first)
		defer release()
		waiting := waitForAuthorization(t, p, bearer, body)
		if err := p.RevokeForController(t.Context(), first.WorkerUID, first.Launch); err != nil {
			t.Fatalf("waiting worker blocked durable revocation: %v", err)
		}
		release()
		if err := <-waiting; !errors.Is(err, ErrRevoked) {
			t.Fatalf("pending dispatch did not see acknowledged revocation: %v", err)
		}
		if _, err := p.Authorize(t.Context(), second.WorkerUID, secondBearer, body); err != nil {
			t.Fatalf("revoked launch consumed budget: %v", err)
		}
	})
}

func TestAdministratorRevokesConsumedGrantWithoutRefund(t *testing.T) {
	p, state := testPolicy(t, 2)
	first, firstBearer, body := testGrant(t, 1, "one")
	second, secondBearer, _ := testGrant(t, 2, "two")
	if err := p.ApprovePlan(t.Context(), []Grant{first, second}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Authorize(t.Context(), first.WorkerUID, firstBearer, body); err != nil {
		t.Fatal(err)
	}
	before, err := spend.BrokerLedgerDigest(t.Context(), state, p.config.Pool, p.config.stateDirectory())
	if err != nil {
		t.Fatal(err)
	}
	unknown := first.Launch
	unknown.Run.RunID = "unknown"
	if err := p.Revoke(t.Context(), unknown); !errors.Is(err, ErrDenied) {
		t.Fatalf("unapproved launch received acknowledgment: %v", err)
	}
	if err := p.Revoke(t.Context(), first.Launch); err != nil {
		t.Fatalf("could not revoke a launch that already held funds: %v", err)
	}
	after, err := spend.BrokerLedgerDigest(t.Context(), state, p.config.Pool, p.config.stateDirectory())
	if err != nil || before != after {
		t.Fatalf("revocation rewrote prior spend: %v", err)
	}
	if _, err := p.Authorize(t.Context(), second.WorkerUID, secondBearer, body); !errors.Is(err, spend.ErrExhausted) {
		t.Fatalf("revoked launch incorrectly freed spend: %v", err)
	}
}
