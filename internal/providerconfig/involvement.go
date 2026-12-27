package providerconfig

import (
	"slices"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Involvement is a draft preference. It cannot authorize an effect.
type Involvement map[string]string

var stages = [...]string{"intake", "plan", "spend", "repair", "handoff", "push", "draft", "ready", "request_reviews", "review", "merge", "build", "attest", "release", "deploy", "rollback"}

func (p Involvement) valid() bool {
	count := 0
	for _, stage := range stages {
		choice, ok := p[stage]
		if !ok {
			continue
		}
		count++
		if choice != "ask" && choice != "block" && (choice != "automatic" || restricted(stage)) {
			return false
		}
	}
	return count == len(p)
}

func restricted(stage string) bool {
	switch stage {
	case "release", "deploy", "rollback":
		return true
	}
	return false
}

type StagePreview struct {
	Preference         string `json:"preference,omitempty"`
	PreviousPreference string `json:"previous_preference,omitempty"`
	PreferenceChanged  bool   `json:"preference_changed,omitempty"`
	Constrained        bool   `json:"constrained,omitempty"`
	Stage              string `json:"stage"`
	Choice             string `json:"choice"`
	Source             string `json:"source"`
	Changed            bool   `json:"changed"`
	Before             string `json:"before,omitempty"`
	BeforeSource       string `json:"before_source,omitempty"`
}

// SampleBudget is an upper bound for a new metered OpenAI task. It
// deliberately excludes live balances, quotes and execution authority.
type SampleBudget struct {
	Ceiling     int64  `json:"ceiling_cents"`
	Rule        string `json:"rule"`
	RepairBlock string `json:"repair_block,omitempty"`
}

func sampleBudget(b *contracts.BudgetPolicy, scope *contracts.Scope) *SampleBudget {
	if b == nil {
		return nil
	}
	var result SampleBudget
	apply := func(source string, limits contracts.BudgetLimits) {
		for _, cap := range []struct {
			name  string
			cents int64
		}{
			{"task", limits.Task}, {"day", limits.Daily}, {"month", limits.Monthly},
		} {
			if result.Rule == "" || cap.cents < result.Ceiling {
				result.Ceiling, result.Rule = cap.cents, source+" / "+cap.name
			}
		}
		if limits.Repairs == 0 && result.RepairBlock == "" {
			result.RepairBlock = source
		}
	}
	apply("Installation", b.Installation)
	if provider, ok := b.Providers["openai"]; ok {
		apply("OpenAI", provider)
	}
	for _, repo := range b.Repositories {
		if scope != nil && repo.Scope == *scope {
			apply("Repository", repo.Limits)
		}
	}
	return &result
}

type InvolvementPreview struct {
	Budget       *SampleBudget    `json:"sample_budget,omitempty"`
	SampleWrites []string         `json:"sample_writes"`
	RepairWrites []string         `json:"repair_writes"`
	RepairPauses []string         `json:"repair_pauses"`
	RepairStop   string           `json:"repair_stop,omitempty"`
	SamplePauses []string         `json:"sample_pauses"`
	SampleStop   string           `json:"sample_stop,omitempty"`
	Scope        *contracts.Scope `json:"scope,omitempty"`
	Stages       []StagePreview   `json:"stages"`
}

func preference(base, repo Involvement, stage string) (string, string) {
	choice := base[stage]
	source := "Installation"
	if choice == "" {
		source = "Default"
		choice = "ask"
		if restricted(stage) {
			choice = "block"
		}
	}
	override := repo[stage]
	if override == "block" || (override == "ask" && choice != "block") || (override == "automatic" && choice == "automatic") {
		return override, "Repository"
	}
	return choice, source
}

// Simulate a metered task through attestation. A rejected first build
// needs a repair decision and a new reservation before the second build.
func samplePath(entries []StagePreview, repair bool, budget *SampleBudget) ([]string, string, []string) {
	writes := []string{}
	pauses := []string{}
	for _, entry := range entries {
		if restricted(entry.Stage) || (entry.Stage == "repair" && !repair) {
			continue
		}
		if budget != nil && ((entry.Stage == "spend" && budget.Ceiling == 0) ||
			(entry.Stage == "repair" && budget.RepairBlock != "")) {
			return pauses, entry.Stage, writes
		}
		switch entry.Choice {
		case "ask":
			pauses = append(pauses, entry.Stage)
		case "block":
			return pauses, entry.Stage, writes
		}
		switch entry.Stage {
		case "push", "draft", "ready", "request_reviews", "review", "merge":
			writes = append(writes, entry.Stage)
		}
		// The same spending preference applies to both attempts. A block
		// would already have stopped the sample at the first reservation.
		if repair && entry.Stage == "repair" && slices.Contains(pauses, "spend") {
			pauses = append(pauses, "spend")
		}
	}
	return pauses, "", writes
}

// PreviewInvolvement compares effective preferences for a hypothetical eligible
// task. Live evidence, authority and branch rules are deliberately not inferred.
func PreviewInvolvement(previous Snapshot, next Config) ([]InvolvementPreview, error) {
	if err := next.Validate(); err != nil {
		return nil, err
	}
	old := map[contracts.Scope]Involvement{}
	for _, repo := range previous.Config.Repositories {
		old[repo.Scope] = repo.Involvement
	}
	preview := func(scope *contracts.Scope, before, after Involvement) InvolvementPreview {
		row := InvolvementPreview{Scope: scope, Budget: sampleBudget(next.Budget, scope)}
		saved, proposed := before, after
		if scope == nil {
			saved, proposed = previous.Config.Involvement, next.Involvement
		}
		for _, stage := range stages {
			choice, source := preference(next.Involvement, after, stage)
			prior, from := preference(previous.Config.Involvement, before, stage)
			entry := StagePreview{Stage: stage, Choice: choice, Source: source}
			entry.Preference = proposed[stage]
			entry.Constrained = entry.Preference != "" && entry.Preference != choice
			if entry.Preference != saved[stage] {
				entry.PreferenceChanged = true
				entry.PreviousPreference = saved[stage]
			}
			if choice != prior || from != source {
				entry.Changed = true
				entry.Before = prior
				entry.BeforeSource = from
			}
			row.Stages = append(row.Stages, entry)
		}
		row.SamplePauses, row.SampleStop, row.SampleWrites = samplePath(row.Stages, false, row.Budget)
		row.RepairPauses, row.RepairStop, row.RepairWrites = samplePath(row.Stages, true, row.Budget)
		return row
	}
	result := []InvolvementPreview{preview(nil, nil, nil)}
	for _, repo := range next.Repositories {
		result = append(result, preview(&repo.Scope, old[repo.Scope], repo.Involvement))
	}
	return result, nil
}

// TrialGrant is a simulation input only. No production action accepts it.
type TrialGrant struct {
	Scope                      contracts.Scope
	Revision, Actor, Directory string
	Operations                 []string
}

type TrialFacts struct {
	Scope                                                  contracts.Scope
	Actor, Stage, AdmittedRevision                         string
	Paths                                                  []string
	LowRisk, HostPermits, EvidenceCurrent, BudgetAvailable bool
	HumanRequired                                          bool
}

// ModelIntervention evaluates one prospective transition using fresh facts.
// Callers must supply all changed paths, including both sides of renames.
func ModelIntervention(current Snapshot, grant TrialGrant, task TrialFacts) (string, string) {
	if current.Config.Validate() != nil || current.Revision == "" || current.Revision != task.AdmittedRevision || grant.Revision != current.Revision {
		return "block", "Re-admit under the current settings revision"
	}
	if task.Scope != grant.Scope || task.Actor == "" || task.Actor != grant.Actor || !slices.Contains(stages[:], task.Stage) || !slices.Contains(grant.Operations, task.Stage) {
		return "block", "Outside delegated scope"
	}
	if !task.HostPermits || !task.EvidenceCurrent || !task.BudgetAvailable {
		return "block", "Host, evidence or funding requirement unmet"
	}
	if !contracts.ValidProposalPath(grant.Directory) || grant.Directory == "." || strings.Contains(grant.Directory, "\\") || len(task.Paths) == 0 {
		return "block", "Unknown path scope"
	}
	for _, file := range task.Paths {
		if !contracts.ValidProposalPath(file) || strings.Contains(file, "\\") || !strings.HasPrefix(file, grant.Directory+"/") {
			return "block", "Changed files outside delegation"
		}
	}
	for _, repo := range current.Config.Repositories {
		if repo.Scope != task.Scope {
			continue
		}
		choice, source := preference(current.Config.Involvement, repo.Involvement, task.Stage)
		if choice != "block" && (!task.LowRisk || task.HumanRequired) {
			return "ask", "Independent decision required"
		}
		return choice, source
	}
	return "block", "Repository not enrolled"
}
