package github

import (
	"context"
	"encoding/json/jsontext"
	"sync/atomic"
	"testing"
	"time"
)

func TestMergeBypassInspectsEveryEffectiveRulesetTwice(t *testing.T) {
	active := []mergeProtectionRule{
		{Type: "pull_request", RulesetID: 81, Source: "fixture/example", SourceType: "Repository"},
		{Type: "deletion", RulesetID: 81, Source: "fixture/example", SourceType: "Repository"},
		{Type: "required_status_checks", RulesetID: 82, Source: "fixture", SourceType: "Organization"},
	}
	for _, test := range []struct {
		name, want string
	}{
		{"explicitly-empty", "no_bypass_actors_observed"},
		{"actor-present", "bypass_actors_present"},
		{"omitted-by-permissions", "bypass_inventory_unconfirmed"},
		{"foreign-ruleset", "bypass_inventory_unconfirmed"},
		{"inaccessible-parent", "bypass_inventory_unconfirmed"},
		{"settings-changed", "bypass_inventory_changed_during_readback"},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := map[uint64]int{}
			reader := func(_ context.Context, path string, result any) bool {
				out := result.(*mergeRulesetDetail)
				var from mergeProtectionRule
				switch path {
				case testRepo + "/rulesets/81?includes_parents=true":
					from = active[0]
				case testRepo + "/rulesets/82?includes_parents=true":
					from = active[2]
				default:
					t.Fatalf("ruleset endpoint escaped scope: %s", path)
				}
				actors := []jsontext.Value{}
				*out = mergeRulesetDetail{ID: from.RulesetID, Source: from.Source,
					SourceType: from.SourceType, Target: "branch", Enforcement: "active",
					UpdatedAt: observedTime.Add(-time.Hour), Bypass: &actors}
				calls[from.RulesetID]++
				if from.RulesetID == 82 {
					switch test.name {
					case "actor-present":
						actors = append(actors, jsontext.Value(`{"actor_type":"Integration"}`))
					case "omitted-by-permissions":
						out.Bypass = nil
					case "foreign-ruleset":
						out.Source = "somewhere-else"
					case "inaccessible-parent":
						return false
					case "settings-changed":
						if calls[82] == 2 {
							out.UpdatedAt = observedTime
						}
					}
				}
				return true
			}
			if got := observeMergeBypass(t.Context(), reader, testRepo, active, func() time.Time { return observedTime }); got != test.want {
				t.Fatalf("got %q, expected %q", got, test.want)
			}
			if test.want == "no_bypass_actors_observed" && (calls[81] != 2 || calls[82] != 2) {
				t.Fatalf("did not read each active ruleset twice: %v", calls)
			}
		})
	}
}

func TestMergeBypassRejectsConflictingPublicRulesetProvenance(t *testing.T) {
	rules := []mergeProtectionRule{
		{Type: "pull_request", RulesetID: 81, Source: "fixture/example", SourceType: "Repository"},
		{Type: "deletion", RulesetID: 81, Source: "alternate", SourceType: "Organization"},
	}
	var called atomic.Bool
	reader := func(context.Context, string, any) bool { called.Store(true); return true }
	if got := observeMergeBypass(t.Context(), reader, testRepo, rules, time.Now); got != "bypass_inventory_unconfirmed" || called.Load() {
		t.Fatalf("inconsistent provenance initiated a lookup: %s", got)
	}
}
