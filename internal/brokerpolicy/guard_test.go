package brokerpolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

func TestOversizeApprovalAggregateLeavesExistingAuthorityUsable(t *testing.T) {
	p, state := testPolicy(t, 2)
	existing, bearer, body := testGrant(t, 1, "approved")
	if err := p.ApprovePlan(t.Context(), []Grant{existing}); err != nil {
		t.Fatal(err)
	}
	// HTML escaping expands these valid source fields. Each batch fits the
	// command's plan limit, but together they exceed the approvals file limit.
	task := fundedTask()
	task.Preimage = "# " + strings.Repeat("<", 8192-3) + "\n"
	task.Task.PreimageSHA256 = contracts.SHA256([]byte(task.Preimage))
	task.Task.Instructions = "Keep the original source.\n" + strings.Repeat("<", 4000)
	template, _, _, _ := prepareGrant(t, 2, "template", task)
	const batchSize = 12
	var grants []Grant
	for i := range 3 * batchSize {
		g := template
		g.Launch.Run.RunID = strconv.Itoa(i)
		g.CredentialSHA256 = contracts.SHA256([]byte("synthetic-bearer-" + g.Launch.Run.RunID))
		grants = append(grants, g)
	}
	for _, start := range []int{0, batchSize, 2 * batchSize} {
		raw, err := json.Marshal(grants[start : start+batchSize])
		if err != nil || len(raw) > 1<<20 {
			t.Fatalf("expected a batch that fits the command limit: %d bytes, %v", len(raw), err)
		}
	}
	for _, start := range []int{0, batchSize} {
		if err := p.ApprovePlan(t.Context(), grants[start:start+batchSize]); err != nil {
			t.Fatalf("approval batch %d should fit: %v", start, err)
		}
	}
	paths := []string{filepath.Join(p.guardPath, guardName), filepath.Join(state, approvalsName), filepath.Join(state, "reservations.json")}
	previous := make(map[string][]byte, len(paths))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		previous[path] = raw
	}
	rejected := p.ApprovePlan(t.Context(), grants[2*batchSize:])
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(raw, previous[path]) {
			t.Fatalf("oversize validation changed %s: %v", filepath.Base(path), err)
		}
	}
	if !errors.Is(rejected, spend.ErrExhausted) {
		t.Fatalf("expected an oversize denial: %v", rejected)
	}
	if _, err := p.Authorize(t.Context(), existing.WorkerUID, bearer, body); err != nil {
		t.Fatalf("oversize validation invalidated an existing approval: %v", err)
	}
}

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
	anchor, err := openGuard(t.Context(), p.guardPath, p.config, nil)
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
	dispatch, err := spend.ReserveBrokerDispatch(t.Context(), state, p.config.stateDirectory(), grant, func(current, next string) error {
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
