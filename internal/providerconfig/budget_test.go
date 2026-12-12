package providerconfig

import (
	"errors"
	"os"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestScopedBudgetRoundTripAndRepairHold(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	scope := contracts.Scope{ProjectID: "factory", RepositoryID: "a", SourceID: "local"}
	cfg := Empty()
	cfg.Connections = []Connection{{ID: "synthetic", RouteID: SyntheticRoute, Enabled: true}}
	cfg.Repositories = []Repository{{Scope: scope, Allowed: []string{"synthetic"}, Selection: "synthetic"}}
	l := contracts.BudgetLimits{Monthly: 10000, Daily: 1500, Task: 300, Warning: 75, Repairs: 1}
	cfg.Budget = &contracts.BudgetPolicy{Installation: l, Providers: map[string]contracts.BudgetLimits{"openai": l}}
	l.Repairs = 0
	cfg.Budget.Repositories = []contracts.RepositoryBudget{{Scope: scope, Limits: l}}
	saved, err := Save(t.Context(), dir, "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil || got.Config.Budget.Providers["openai"].Monthly != 10000 || got.Config.Budget.Repositories[0].Limits != l {
		t.Fatal("lost scoped limits", err)
	}
	pin := contracts.ProviderSelection{ConnectionID: "synthetic", RouteID: SyntheticRoute, Revision: saved.Revision}
	starts := 0
	start := func() error { starts++; return nil }
	if err := GuardAttempt(t.Context(), dir, scope, pin, 1, start); err != nil {
		t.Fatal(err)
	}
	if err := GuardAttempt(t.Context(), dir, scope, pin, 2, start); !errors.Is(err, ErrDenied) || starts != 1 {
		t.Fatal("repair not held", err)
	}
	for _, bad := range []func(*contracts.BudgetPolicy){
		func(b *contracts.BudgetPolicy) { b.Installation.Warning = 0 },
		func(b *contracts.BudgetPolicy) { b.Installation.Repairs = 2 },
		func(b *contracts.BudgetPolicy) { b.Installation.Task = -1 },
		func(b *contracts.BudgetPolicy) { b.Repositories[0].Scope.ProjectID = "unknown" },
		func(b *contracts.BudgetPolicy) { b.Repositories = append(b.Repositories, b.Repositories[0]) },
		func(b *contracts.BudgetPolicy) { b.Providers["unknown"] = l },
	} {
		snapshot, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		bad(snapshot.Config.Budget)
		if !errors.Is(snapshot.Config.Validate(), ErrInvalid) {
			t.Fatal("invalid limits accepted")
		}
	}
	cfg.Budget = nil
	if _, err := Save(t.Context(), dir, saved.Revision, cfg); !errors.Is(err, ErrInvalid) {
		t.Fatal("silent removal of funding limits")
	}
}
