package spend

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestParentTaskFundingSurvivesConcurrentRetryAndRejectsCopies(t *testing.T) {
	child, _, _, e := fundedTaskFixture(t, "units.py")
	parent, pool := testPool(t, 8)
	release := contracts.SHA256([]byte("reviewed gateway release"))
	input, err := contracts.Digest(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyTaskFunding(t.Context(), parent, pool, child, e, release, input); err == nil {
		t.Fatal("verification minted funding")
	}
	var receipts [2]TaskFundingReceipt
	var failures [2]error
	var group sync.WaitGroup
	for i := range receipts {
		group.Go(func() {
			receipts[i], failures[i] = FundTask(t.Context(), parent, pool, child, e, release, input)
		})
	}
	group.Wait()
	if failures[0] != nil || failures[1] != nil || receipts[0] != receipts[1] || receipts[0].ReservedMicroUSD != 4 {
		t.Fatalf("concurrent exact debit: %+v, %v", receipts, failures)
	}
	if got, err := VerifyTaskFunding(t.Context(), parent, pool, child, e, release, input); err != nil || got != receipts[0] {
		t.Fatalf("funding readback: %+v, %v", got, err)
	}
	ledgerAfter, err := os.ReadFile(filepath.Join(parent, ledgerName))
	if err != nil {
		t.Fatal(err)
	}
	changed := contracts.SHA256([]byte("different release"))
	if _, err := FundTask(t.Context(), parent, pool, child, e, changed, input); !errors.Is(err, ErrConsumed) {
		t.Fatalf("substituted release: %v", err)
	}
	if _, err := VerifyTaskFunding(t.Context(), parent, pool, child, e, release, changed); !errors.Is(err, ErrConsumed) {
		t.Fatalf("substituted enrollment: %v", err)
	}
	if _, err := FundTask(t.Context(), child, e.Terms.Pool, child, e, release, input); err == nil {
		t.Fatal("child funded itself")
	}
	clone, _ := testPool(t, 8)
	if err := os.WriteFile(filepath.Join(clone, ledgerName), ledgerAfter, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyTaskFunding(t.Context(), clone, pool, child, e, release, input); !errors.Is(err, ErrConsumed) {
		t.Fatalf("copied ledger authenticated the original directory: %v", err)
	}
	copiedChild, _ := testPool(t, e.Terms.Pool.LimitMicroUSD)
	childLedger, err := os.ReadFile(filepath.Join(child, ledgerName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copiedChild, ledgerName), childLedger, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyTaskFunding(t.Context(), parent, pool, copiedChild, e, release, input); !errors.Is(err, ErrConsumed) {
		t.Fatalf("copied unused child authenticated the original allocation: %v", err)
	}
	if err := withLedger(t.Context(), parent, pool, func(_ *os.Root, s ledger, left int64) error {
		if len(s.Reservations) != 1 || left != 4 {
			t.Errorf("unexpected aggregate balance after retries: %d reservations, %d left", len(s.Reservations), left)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	small, smallPool := testPool(t, 3)
	if _, err := FundTask(t.Context(), small, smallPool, child, e, release, input); !errors.Is(err, ErrExhausted) {
		t.Fatalf("over-budget request: %v", err)
	}
	if err := CheckFundedActivation(t.Context(), child, e); err != nil {
		t.Fatalf("parent funding changed the child ledger: %v", err)
	}
}
