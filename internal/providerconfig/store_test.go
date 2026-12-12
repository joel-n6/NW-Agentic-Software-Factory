package providerconfig

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestSelectionGuardSerializesDisableAgainstReservation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo-a", SourceID: "native"}
	b := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo-b", SourceID: "native"}
	config := Empty()
	config.Connections = []Connection{
		{ID: "first", RouteID: SyntheticRoute, Enabled: true},
		{ID: "second", RouteID: SyntheticRoute, Enabled: true},
	}
	config.Repositories = []Repository{
		{Scope: a, Allowed: []string{"first"}, Selection: "first"},
		{Scope: b, Allowed: []string{"second"}, Selection: "second"},
	}
	first, err := Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	pin := contracts.ProviderSelection{ConnectionID: "first", RouteID: SyntheticRoute, Revision: first.Revision}
	disabled := config
	disabled.Connections = append([]Connection(nil), config.Connections...)
	disabled.Connections[0].Enabled = false
	if err := GuardSelection(t.Context(), dir, a, pin, func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if _, err := Save(ctx, dir, first.Revision, disabled); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("settings save crossed the reservation lock: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(t.Context(), dir, first.Revision, disabled); err != nil {
		t.Fatal(err)
	}
	if err := GuardSelection(t.Context(), dir, a, pin, func() error {
		t.Error("a disabled connection reached reservation")
		return nil
	}); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected disabled selection refusal, got %v", err)
	}
	pin.ConnectionID = "second"
	if err := GuardSelection(t.Context(), dir, b, pin, func() error { return nil }); err != nil {
		t.Fatalf("disable affected a different repository's reservation: %v", err)
	}
}

func TestSettingsRoundTripAndRepositorySelection(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo-a", SourceID: "native"}
	b := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo-b", SourceID: "native"}
	config := Empty()
	config.Connections = []Connection{{ID: "sandbox", RouteID: SyntheticRoute, Enabled: true}, {ID: "broker", RouteID: BrokerRoute, CredentialRef: BrokerKeyRef, Enabled: true}}
	config.Repositories = []Repository{{Scope: a, Allowed: []string{"sandbox", "broker"}, Selection: "sandbox"}, {Scope: b, Allowed: []string{"sandbox"}, Selection: "sandbox"}}
	first, err := Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	config.Repositories[1].Selection = "broker"
	if _, err := Save(t.Context(), dir, first.Revision, config); !errors.Is(err, ErrInvalid) {
		t.Fatalf("foreign choice accepted: %v", err)
	}
	config.Repositories[1].Selection = "sandbox"
	config.Repositories[0].Selection = "broker"
	next, err := Save(t.Context(), dir, first.Revision, config)
	if err != nil || next.Revision == first.Revision {
		t.Fatalf("revised settings failed: %v", err)
	}
	if _, err := Save(t.Context(), dir, first.Revision, config); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale editor overwrote newer settings: %v", err)
	}
	reopened, err := Load(dir)
	if err != nil || reopened.Revision != next.Revision {
		t.Fatalf("saved settings not recovered: %v", err)
	}
	for scope, want := range map[contracts.Scope]string{a: "broker", b: "sandbox"} {
		entry, err := reopened.Selected(scope)
		if err != nil || entry.ID != want {
			t.Fatalf("wrong scope selected %s: %v", entry.ID, err)
		}
	}
	config.Connections[1].Enabled = false
	disabled, err := Save(t.Context(), dir, next.Revision, config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := disabled.Selected(a); !errors.Is(err, ErrDenied) {
		t.Fatalf("disabled connection remained selectable: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, settingsFile))
	if err != nil || info.Mode() != 0600 {
		t.Fatal("settings were not stored as a private file")
	}
}

func TestSettingsRejectSecretsAndConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := Empty()
	config.Connections = []Connection{{ID: "broker", RouteID: BrokerRoute, CredentialRef: "fixture-plaintext-canary"}}
	if _, err := Save(t.Context(), dir, "", config); !errors.Is(err, ErrInvalid) {
		t.Fatalf("arbitrary credential reference accepted: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("invalid settings left files on disk")
	}
	config.Connections[0].CredentialRef = BrokerKeyRef
	var writers sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		writers.Go(func() {
			_, err := Save(t.Context(), dir, "", config)
			results <- err
		})
	}
	writers.Wait()
	errorsByWriter := []error{<-results, <-results}
	if !(errorsByWriter[0] == nil && errors.Is(errorsByWriter[1], ErrConflict) ||
		errorsByWriter[1] == nil && errors.Is(errorsByWriter[0], ErrConflict)) {
		t.Fatalf("initial revision admitted both writers: %v", errorsByWriter)
	}
}
