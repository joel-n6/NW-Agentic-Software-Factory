package brokerpolicy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

func TestSameDirectorySpendSnapshotCannotReopenDispatches(t *testing.T) {
	const charge = 2
	p, state := testPolicy(t, 2*charge)
	first, firstBearer, body := testGrant(t, 1, "one")
	second, secondBearer, _ := testGrant(t, 2, "two")
	if err := p.ApprovePlan(t.Context(), []Grant{first, second}); err != nil {
		t.Fatal(err)
	}
	// A normal filesystem backup can replace the files while leaving the
	// installation directory (and its original device/inode) intact.
	beforeSpend := saveState(t, state)
	if _, err := p.Authorize(t.Context(), uint32(os.Geteuid()), firstBearer, body); err != nil {
		t.Fatal(err)
	}
	afterSpend := saveState(t, state)
	beforeSpend.restore(t, state)
	for _, bearer := range []string{firstBearer, secondBearer} {
		if _, err := p.Authorize(t.Context(), uint32(os.Geteuid()), bearer, body); !errors.Is(err, errCheckpoint) {
			t.Fatalf("open broker admitted a restore or reused its budget: %v", err)
		}
	}
	if _, err := Open(t.Context(), state, p.guardPath); !errors.Is(err, errCheckpoint) {
		t.Fatalf("restart accepted stale spend: %v", err)
	}
	afterSpend.restore(t, state)
	reopened, err := Open(t.Context(), state, p.guardPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Authorize(t.Context(), uint32(os.Geteuid()), firstBearer, body); !errors.Is(err, spend.ErrConsumed) {
		t.Fatalf("matching state no longer retained its original spend: %v", err)
	}
	if _, err := reopened.Authorize(t.Context(), uint32(os.Geteuid()), secondBearer, body); err != nil {
		t.Fatalf("matching latest state could not resume within its remaining budget: %v", err)
	}
}

func TestSameDirectoryApprovalSnapshotCannotReopenApprovedWork(t *testing.T) {
	p, state := testPolicy(t, 10_000)
	first, bearer, body := testGrant(t, 1, "one")
	second, _, _ := testGrant(t, 2, "two")
	if err := p.ApprovePlan(t.Context(), []Grant{first}); err != nil {
		t.Fatal(err)
	}
	previous := saveState(t, state)
	if err := p.ApprovePlan(t.Context(), []Grant{second}); err != nil {
		t.Fatal(err)
	}
	previous.restore(t, state)
	if _, err := p.Authorize(t.Context(), uint32(os.Geteuid()), bearer, body); !errors.Is(err, errCheckpoint) {
		t.Fatalf("broker admitted an older approval snapshot: %v", err)
	}
	if err := p.ApprovePlan(t.Context(), []Grant{second}); !errors.Is(err, errCheckpoint) {
		t.Fatalf("approval update silently repaired a stale snapshot: %v", err)
	}
}

func TestUnacknowledgedMirrorWriteLeavesSpendFenced(t *testing.T) {
	p, state := testPolicy(t, 10_000)
	approved, bearer, body := testGrant(t, 1, "one")
	if err := p.ApprovePlan(t.Context(), []Grant{approved}); err != nil {
		t.Fatal(err)
	}
	anchor, err := openGuard(t.Context(), p.guardPath, p.config)
	if err != nil {
		t.Fatal(err)
	}
	grant := spend.Grant{
		SchemaVersion: version, Pool: p.config.Pool, Launch: approved.Launch,
		Route: "/v1/responses", Model: approved.Quote.Model, CredentialSHA256: approved.CredentialSHA256,
		RequestSHA256: contracts.SHA256(body), RequestBytes: len(body), PricingBasisSHA256: approved.Quote.PricingEvidenceSHA256,
		WorstCaseMicroUSD: 2, NotBefore: approved.NotBefore, ExpiresAt: approved.Quote.ExpiresAt,
	}
	interrupted := errors.New("synthetic interruption after the external checkpoint is durable")
	dispatch, err := spend.ReserveBrokerDispatch(t.Context(), state, p.config.DirectorySHA256, grant, func(current, next string) error {
		if err := anchor.advanceLedger(current, next); err != nil {
			return err
		}
		return interrupted
	})
	anchor.close()
	if dispatch != "" || !errors.Is(err, interrupted) {
		t.Fatalf("interrupted operation returned authority: %q, %v", dispatch, err)
	}
	if _, err := Open(t.Context(), state, p.guardPath); !errors.Is(err, errCheckpoint) {
		t.Fatalf("interrupted state incorrectly resumed: %v", err)
	}
	if _, err := p.Authorize(t.Context(), uint32(os.Geteuid()), bearer, body); !errors.Is(err, errCheckpoint) {
		t.Fatalf("running broker reused uncertain spending: %v", err)
	}
}

func TestExistingIndependentGuardFencesFreshBudgetInSameDirectory(t *testing.T) {
	p, state := testPolicy(t, 10_000)
	entries, err := os.ReadDir(state)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if err := os.Remove(filepath.Join(state, entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
	if err := Initialize(state, p.guardPath, 50_000); !errors.Is(err, errCheckpoint) {
		t.Fatalf("fresh budget initialized over an existing guard: %v", err)
	}
	entries, err = os.ReadDir(state)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed initialization changed restorable state: %v, %v", entries, err)
	}
}

type snapshotEntry struct {
	name string
	mode os.FileMode
	data []byte
}
type snapshot []snapshotEntry

func saveState(t *testing.T, state string) snapshot {
	t.Helper()
	entries, err := os.ReadDir(state)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := make(snapshot, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(state, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		snapshot = append(snapshot, snapshotEntry{name: entry.Name(), mode: info.Mode().Perm(), data: raw})
	}
	return snapshot
}

func (snapshot snapshot) restore(t *testing.T, state string) {
	t.Helper()
	for _, entry := range snapshot {
		replacement, err := os.CreateTemp(state, "restore-")
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := replacement.Write(entry.data)
		if err := errors.Join(writeErr, replacement.Chmod(entry.mode), replacement.Close()); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement.Name(), filepath.Join(state, entry.name)); err != nil {
			t.Fatal(err)
		}
	}
}
