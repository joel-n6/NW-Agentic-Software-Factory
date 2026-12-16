package providerconfig

import (
	"errors"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"os"
	"testing"
)

func TestInvolvementPreview(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c := Empty()
	for _, id := range []string{"a", "b"} {
		c.Repositories = append(c.Repositories, Repository{Scope: contracts.Scope{ProjectID: "demo", RepositoryID: id, SourceID: "native"}, Allowed: []string{}})
	}
	p, err := PreviewInvolvement(Snapshot{}, c)
	if err != nil || len(p) != 3 || len(p[0].Stages) != 15 {
		t.Fatal(p, err)
	}
	for _, s := range p[0].Stages {
		if s.Choice == "automatic" || s.Changed {
			t.Fatal(s)
		}
	}
	c.Involvement = Involvement{"push": "automatic", "merge": "block"}
	c.Repositories[0].Involvement = Involvement{"push": "ask", "merge": "automatic", "repair": "automatic"}
	saved, err := Save(t.Context(), dir, "", c)
	if err != nil {
		t.Fatal(err)
	}
	current, err := Load(dir)
	if err != nil || current.Revision != saved.Revision {
		t.Fatal(err)
	}
	p, err = PreviewInvolvement(Snapshot{}, current.Config)
	if err != nil {
		t.Fatal(err)
	}
	if p[1].Stages[5].Choice != "ask" || p[2].Stages[5].Choice != "automatic" || p[1].Stages[9].Choice != "block" || p[1].Stages[3].Choice != "ask" {
		t.Fatal(p)
	}
	if _, err = Save(t.Context(), dir, "", Empty()); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	for _, invalid := range []Involvement{{"other": "ask"}, {"plan": "yes"}, {"deploy": "automatic"}, {"rollback": "automatic"}, {"release": "automatic"}} {
		c.Repositories[0].Involvement = invalid
		if _, err = PreviewInvolvement(current, c); !errors.Is(err, ErrInvalid) {
			t.Fatal(invalid, err)
		}
	}
}

func TestTrialTransitionRequiresCurrentNarrowGrant(t *testing.T) {
	scope := contracts.Scope{ProjectID: "demo", RepositoryID: "one", SourceID: "native"}
	c := Empty()
	c.Repositories = []Repository{{Scope: scope, Allowed: []string{}}}
	c.Involvement = Involvement{"merge": "automatic"}
	current := Snapshot{Revision: "v1", Config: c}
	grant := TrialGrant{Scope: scope, Revision: "v1", Actor: "owner", Directory: "docs", Operations: []string{"merge"}}
	trial := TrialFacts{Scope: scope, Actor: "owner", Stage: "merge", AdmittedRevision: "v1", Paths: []string{"docs/example.md"}, LowRisk: true, HostPermits: true, EvidenceCurrent: true, BudgetAvailable: true}
	for name, change := range map[string]func(*TrialFacts){
		"stale":           func(f *TrialFacts) { f.AdmittedRevision = "v0" },
		"another actor":   func(f *TrialFacts) { f.Actor = "visitor" },
		"another project": func(f *TrialFacts) { f.Scope.ProjectID = "another" },
		"operation":       func(f *TrialFacts) { f.Stage = "push" },
		"escape":          func(f *TrialFacts) { f.Paths = []string{"docs/../code.go"} },
		"rename":          func(f *TrialFacts) { f.Paths = []string{"docs/a", "docs-old/b"} },
		"host":            func(f *TrialFacts) { f.HostPermits = false },
		"funding":         func(f *TrialFacts) { f.BudgetAvailable = false },
		"evidence":        func(f *TrialFacts) { f.EvidenceCurrent = false },
	} {
		f := trial
		change(&f)
		if got, _ := ModelIntervention(current, grant, f); got != "block" {
			t.Error(name, got)
		}
	}
	if got, _ := ModelIntervention(current, grant, trial); got != "automatic" {
		t.Fatal(got)
	}
	trial.HumanRequired = true
	if got, _ := ModelIntervention(current, grant, trial); got != "ask" {
		t.Fatal(got)
	}
	trial.HumanRequired = false
	trial.LowRisk = false
	if got, _ := ModelIntervention(current, grant, trial); got != "ask" {
		t.Fatal(got)
	}
	current.Revision = "v2"
	if got, _ := ModelIntervention(current, grant, trial); got != "block" {
		t.Fatal(got)
	}
}
