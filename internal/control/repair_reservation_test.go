package control

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// Exercise the actual journal guard without a worker, enrollment or live App.
// Admission has already checked the service signature and attempt identity.
func TestRepairReservation(t *testing.T) {
	scope := contracts.Scope{ProjectID: "demo", RepositoryID: "repo", SourceID: "git"}
	cfg := providerconfig.Empty()
	cfg.Involvement = providerconfig.Involvement{"repair": "automatic"}
	cfg.Connections = []providerconfig.Connection{{ID: "test", RouteID: providerconfig.SyntheticRoute, Enabled: true}}
	cfg.Repositories = []providerconfig.Repository{{Scope: scope, Allowed: []string{"test"}, Selection: "test"}}
	n := clampNative{providerSettings: clampPrivateRoot(t)}
	save := func(previous string) string {
		t.Helper()
		s, err := providerconfig.Save(t.Context(), n.providerSettings, previous, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s.Revision
	}
	first := save("")
	pin := contracts.ProviderSelection{ConnectionID: "test", RouteID: providerconfig.SyntheticRoute, Revision: first}
	call := contracts.DeliveryCall{Scope: scope, Attempt: 2, DraftRepair: &contracts.DraftRepair{Service: contracts.DraftRepairServiceDecision{Principal: "service", Signature: "fixture", SettingsRevision: first}}}
	run := func(name string, call contracts.DeliveryCall, selection *contracts.ProviderSelection, want bool) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			guard := n.reservationGuard(call, selection)
			if guard == nil {
				t.Fatal("no reservation guard")
			}
			reservations := 0
			err := guard(t.Context(), contracts.LaunchRequest{Ref: contracts.LaunchRef{Scope: scope}, Provider: selection}, func() error {
				reservations++
				return nil
			})
			if want && (err != nil || reservations != 1) || !want && (!errors.Is(err, providerconfig.ErrDenied) || reservations != 0) {
				t.Fatalf("reserved %d times, expected permission %t, got %v", reservations, want, err)
			}
		})
	}
	run("authorized correction", call, &pin, true)
	run("missing settings", call, nil, false)
	other := pin
	other.RouteID = providerconfig.BrokerRoute
	run("paid route", call, &other, false)
	other = pin
	other.ConnectionID = "other"
	run("different selection", call, &other, false)
	call.Attempt = 1
	run("wrong attempt", call, &pin, false)
	call.Attempt = 2
	cfg.Involvement["repair"] = "block"
	blocked := save(first)
	run("revoked after plan approval", call, &pin, false)
	updated := pin
	updated.Revision = blocked
	run("replanned after revocation", call, &updated, false)
	call.DraftRepair.Service.SettingsRevision = blocked
	run("matching revision with blocked repair", call, &updated, false)
	call.DraftRepair.Service.SettingsRevision = first
	cfg.Involvement["repair"] = "automatic"
	restored := save(blocked)
	run("restoring earlier content cannot revive the grant", call, &pin, false)
	updated.Revision = restored
	run("a new plan cannot revive the grant", call, &updated, false)
	call.DraftRepair.Service.SettingsRevision = restored
	run("new decision with a stale plan", call, &pin, false)
	run("new decision with a current plan", call, &updated, true)
	// The settings revision must remain protected up to durable reservation.
	guard := n.reservationGuard(call, &updated)
	err := guard(t.Context(), contracts.LaunchRequest{Ref: contracts.LaunchRef{Scope: scope}, Provider: &updated}, func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if _, err := providerconfig.Save(ctx, n.providerSettings, restored, cfg); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("save crossed the journal reservation: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Repositories[0].Involvement = providerconfig.Involvement{"repair": "ask"}
	updated.Revision = save(restored)
	call.DraftRepair.Service.SettingsRevision = updated.Revision
	run("repository asks for review", call, &updated, false)
	delegated := call.DraftRepair
	call.DraftRepair = &contracts.DraftRepair{OwnerUID: 1}
	run("supervised selection still valid", call, &pin, true)
	call.DraftRepair = nil
	run("local retry still valid", call, &pin, true)
	if n.reservationGuard(call, nil) != nil {
		t.Fatal("legacy plan unexpectedly requires settings")
	}

	// Match the approved revision in every case so that only the effective
	// repair allowance can stop the reservation.
	call.DraftRepair = delegated
	cfg.Repositories[0].Involvement = nil
	limits := contracts.BudgetLimits{Monthly: 10000, Daily: 1500, Task: 300, Warning: 75, Repairs: 1}
	cfg.Budget = &contracts.BudgetPolicy{Installation: limits, Providers: map[string]contracts.BudgetLimits{},
		Repositories: []contracts.RepositoryBudget{{Scope: scope, Limits: limits}}}
	checkLimits := func(name string, want bool) {
		t.Helper()
		updated.Revision = save(updated.Revision)
		call.DraftRepair.Service.SettingsRevision = updated.Revision
		run(name, call, &updated, want)
	}
	cfg.Budget.Repositories[0].Limits.Repairs = 0
	checkLimits("repository allows no repairs", false)
	cfg.Budget.Repositories[0].Limits.Repairs = 1
	cfg.Budget.Installation.Repairs = 0
	checkLimits("installation allows no repairs", false)
	cfg.Budget.Installation.Repairs = 1
	checkLimits("both limits allow a repair", true)
}
