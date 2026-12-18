package control

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// Exercise the controller and persisted settings guard with inert side effects.
// Preview choices change the stored revision but confer no execution authority.
func TestTrialRejectsChangedSettingsBeforeEveryEffect(t *testing.T) {
	effects := []string{"open", "observe", "ready", "decide", "code", "security", "policy", "gate", "merge"}
	hash := func(s string) string { return contracts.SHA256([]byte(s)) }
	id := contracts.ReviewPullIdentity{Scope: contracts.Scope{ProjectID: "demo", RepositoryID: "repo", SourceID: "native"}, PullNumber: 4, PullID: 55, Base: hash("base"), Head: hash("head")}
	for index, next := range effects {
		t.Run(next, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			save := func(previous, choice string) string {
				t.Helper()
				config := providerconfig.Empty()
				config.Involvement = providerconfig.Involvement{"merge": choice}
				saved, err := providerconfig.Save(t.Context(), dir, previous, config)
				if err != nil {
					t.Fatal(err)
				}
				return saved.Revision
			}
			admitted := save("", "ask")
			guard := trialRevisionGuard(dir, admitted)
			var calls []string
			var revoked string
			revoke := func() { revoked = save(admitted, "block") }
			if index == 0 {
				revoke()
			}
			step := func(name string) {
				calls = append(calls, name)
				if len(calls) == index {
					revoke()
				}
			}
			stages := trialStages{
				guard:   guard,
				open:    func(context.Context) (contracts.ReviewPullIdentity, error) { step("open"); return id, nil },
				observe: func(context.Context, contracts.ReviewPullIdentity) error { step("observe"); return nil },
				ready:   func(context.Context) (string, error) { step("ready"); return hash("proof"), nil },
				decide:  func(context.Context, string) (string, error) { step("decide"); return hash("decision"), nil },
				publish: func(_ context.Context, role string) error { step(role); return nil },
				gate:    func(context.Context, string) error { step("gate"); return nil },
				merge:   func(context.Context, string) (string, error) { step("merge"); return hash("merge"), nil },
				record:  func(string, any) error { return nil },
			}
			if err := stages.run(t.Context()); !errors.Is(err, providerconfig.ErrConflict) || !slices.Equal(calls, effects[:index]) {
				t.Fatalf("expected stop before %s, got %v (%v)", next, calls, err)
			}
			broader := save(revoked, "automatic")
			if err := guard(t.Context()); !errors.Is(err, providerconfig.ErrConflict) {
				t.Fatalf("broader policy resumed old admission: %v", err)
			}
			restored := save(broader, "ask")
			if err := guard(t.Context()); !errors.Is(err, providerconfig.ErrConflict) {
				t.Fatalf("restoration resumed old admission: %v", err)
			}
			if err := trialRevisionGuard(dir, restored)(t.Context()); err != nil {
				t.Fatalf("fresh revision: %v", err)
			}
		})
	}
}
