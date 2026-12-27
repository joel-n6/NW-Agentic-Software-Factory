package main

import (
	"encoding/json"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSettingsInvolvementCLI(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := providerconfig.Empty()
	config.Involvement = providerconfig.Involvement{"push": "automatic", "ready": "automatic", "request_reviews": "ask"}
	config.Budget = &contracts.BudgetPolicy{
		Installation: contracts.BudgetLimits{Task: 80, Daily: 100, Monthly: 150, Warning: 75},
		Providers:    map[string]contracts.BudgetLimits{}, Repositories: []contracts.RepositoryBudget{},
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "draft.json")
	if err = os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"settings", "involvement", "--settings", dir, "--input", input}
	got, err := execute(t.Context(), args, io.Discard)
	want, _ := providerconfig.PreviewInvolvement(providerconfig.Snapshot{}, config)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	if _, err := execute(t.Context(), append(args, "--revision", "stale"), io.Discard); err == nil {
		t.Fatal("stale revision accepted")
	}
}

func TestSettingsHistoryCLI(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := providerconfig.Empty()
	cfg.Involvement = providerconfig.Involvement{"push": "block", "ready": "automatic", "request_reviews": "block"}
	saved, err := providerconfig.Save(t.Context(), dir, "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := execute(t.Context(), []string{"settings", "history", "--settings", dir}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	h, ok := got.(providerconfig.SettingsHistory)
	if !ok || h.Current != saved.Revision || len(h.Entries) != 1 || !reflect.DeepEqual(h.Entries[0].Installation, cfg.Involvement) {
		t.Fatal(got)
	}
}
