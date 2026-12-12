package brokerpolicy

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

func budgetFixture() contracts.BudgetPolicy {
	return contracts.BudgetPolicy{Installation: contracts.BudgetLimits{Monthly: 10000, Daily: 1500, Task: 300, Repairs: 1, Warning: 75}, Providers: map[string]contracts.BudgetLimits{}, Repositories: []contracts.RepositoryBudget{}}
}

func TestBudgetPeriodsAndScopes(t *testing.T) {
	a := contracts.Scope{ProjectID: "demo", RepositoryID: "a", SourceID: "git"}
	b := a
	b.RepositoryID = "b"
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	previous := Grant{Launch: contracts.LaunchRef{Scope: a, Run: contracts.RunRef{WorkflowID: "task", RunID: "a"}}}
	pin, _ := contracts.Digest(previous.Launch)
	for _, tc := range []struct {
		name  string
		scope contracts.Scope
		when  time.Time
		limit string
		deny  bool
	}{
		{"same installation", b, now, "day", true}, {"tomorrow", b, now.Add(-time.Second), "day", false},
		{"shared provider", b, now.Add(-time.Hour), "provider", true}, {"last month", b, now.AddDate(0, -1, 0), "provider", false},
		{"same repository", a, now, "repository", true}, {"different repository", b, now, "repository", false},
		{"same task after rollover", a, now.AddDate(0, -1, 0), "task", true}, {"other task", b, now, "task", false},
		{"no repairs", a, now, "repair", true}, {"paused", b, now, "pause", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := budgetFixture()
			l := policy.Installation
			switch tc.limit {
			case "day":
				policy.Installation.Daily = 1
			case "provider":
				l.Monthly = 1
				policy.Providers["openai"] = l
			case "repository":
				l.Daily = 1
				policy.Repositories = append(policy.Repositories, contracts.RepositoryBudget{Scope: a, Limits: l})
			case "task":
				policy.Installation.Task = 1
			case "repair":
				policy.Installation.Repairs = 0
			case "pause":
				policy.Installation.Monthly = 0
			}
			next := previous
			next.Launch.Scope = tc.scope
			_, err := budgetUsage(&installedBudget{Policy: policy}, 100000, []Grant{previous}, []spend.BrokerCharge{{LaunchSHA256: pin, At: tc.when, Amount: 10000}}, &next, 1, now)
			if tc.deny && !errors.Is(err, spend.ErrExhausted) || !tc.deny && err != nil {
				t.Fatalf("got %v, deny %v", err, tc.deny)
			}
		})
	}
}

func TestBudgetSerializesActualDispatchAndSurvivesRestart(t *testing.T) {
	p, root := testPolicy(t, 50000)
	ctx := t.Context()
	uid := uint32(os.Geteuid())
	first, one, body := testGrant(t, 1, "one")
	second, two, _ := testGrant(t, 2, "two")
	for _, g := range []*Grant{&first, &second} {
		g.Quote.InputMicroUSDPerMillion = 6000
		g.Quote.CacheWriteMicroUSDPerMillion = 6000
	}
	_, cost, err := first.validate(50000)
	if err != nil || cost <= 5000 || cost > 10000 {
		t.Fatalf("fixture charge %d %v", cost, err)
	}
	if err := p.ApprovePlan(ctx, []Grant{first, second}); err != nil {
		t.Fatal(err)
	}
	policy := budgetFixture()
	policy.Installation.Monthly = 1
	change := contracts.BudgetChange{Policy: policy}
	before, err := p.Budget(ctx, uid, &change)
	if err != nil || before.Lifetime != 50000 || before.Reserved != 0 {
		t.Fatalf("apply %v %v", before, err)
	}
	if _, err := p.Budget(ctx, uid, &change); !errors.Is(err, ErrDenied) {
		t.Fatal("stale write accepted")
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, token := range []string{one, two} {
		wg.Go(func() { _, err := p.Authorize(ctx, uid, token, body); results <- err })
	}
	wg.Wait()
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, spend.ErrExhausted) || b == nil && errors.Is(a, spend.ErrExhausted)) {
		t.Fatalf("got %v and %v", a, b)
	}
	p, err = Open(ctx, root, p.guardPath)
	if err != nil {
		t.Fatal(err)
	}
	after, err := p.Budget(ctx, uid, nil)
	if err != nil || after.Reserved != cost || after.Installation.Month != cost || after.Revision != before.Revision || len(after.Repositories) != 1 {
		t.Fatalf("restart %v %v", after, err)
	}
	change.Revision = after.Revision
	change.Policy.Installation.Monthly = 2
	updated, err := p.Budget(ctx, uid, &change)
	if err != nil || updated.Reserved != cost || updated.Lifetime != 50000 {
		t.Fatalf("edited budget altered funding %v %v", updated, err)
	}
}
