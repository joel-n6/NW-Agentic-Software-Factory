package brokerpolicy

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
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
	checkpointPath := filepath.Join(p.guardPath, guardName)
	before, err := os.ReadFile(checkpointPath)
	if err != nil {
		t.Fatal(err)
	}
	ledgerBefore, err := spend.BrokerLedgerDigest(t.Context(), state, p.config.Pool, p.config.DirectorySHA256)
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
	after, err := os.ReadFile(checkpointPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("closing absent or foreign grants rewrote the checkpoint: %v", err)
	}
	ledgerAfter, err := spend.BrokerLedgerDigest(t.Context(), state, p.config.Pool, p.config.DirectorySHA256)
	if err != nil || ledgerBefore != ledgerAfter {
		t.Fatalf("closing absent or foreign grants changed spending state: %v", err)
	}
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
	if err := reopened.ApprovePlan(t.Context(), []Grant{unapproved}); err != nil {
		t.Fatalf("checking for no approval poisoned a fresh operator grant: %v", err)
	}
	if _, err := reopened.Authorize(t.Context(), foreign.WorkerUID, foreignBearer, body); err != nil {
		t.Fatalf("foreign close changed valid launch authority: %v", err)
	}
	if _, err := reopened.Authorize(t.Context(), unapproved.WorkerUID, unapprovedBearer, body); err != nil {
		t.Fatalf("absent approval check consumed budget or changed later approval: %v", err)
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
	before, err := spend.BrokerLedgerDigest(t.Context(), state, p.config.Pool, p.config.DirectorySHA256)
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
	after, err := spend.BrokerLedgerDigest(t.Context(), state, p.config.Pool, p.config.DirectorySHA256)
	if err != nil || before != after {
		t.Fatalf("revocation rewrote prior spend: %v", err)
	}
	if _, err := p.Authorize(t.Context(), second.WorkerUID, secondBearer, body); !errors.Is(err, spend.ErrExhausted) {
		t.Fatalf("revoked launch incorrectly freed spend: %v", err)
	}
}
