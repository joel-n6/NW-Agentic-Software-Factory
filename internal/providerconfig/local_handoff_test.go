package providerconfig

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// These pins come from the same literals encoded by main before ADR-0038.
func TestLocalHandoffPreservesLegacyPins(t *testing.T) {
	for _, tc := range []struct {
		value  any
		digest string
	}{
		{contracts.DraftRepairGrant{Version: 1, Issue: 14, Attempts: 2}, "67291173d9b1bb9dfffc2ca9c3e6370d5e540babe197bf90f5bb06bdbbe91f7c"},
		{TrialRepairScope{EpochID: "trial", File: contracts.RepairTrialFile}, "8ab7d14c69b0283c48cb53f6b590ae3e73ee7f0ec0de0d243d6507b29609b1fc"},
	} {
		got, err := contracts.Digest(tc.value)
		if err != nil || got != tc.digest {
			t.Fatalf("legacy %T digest changed: %v", tc.value, err)
		}
	}
}

func checkLocalHandoff(t *testing.T, base Snapshot, original contracts.Enrollment, now time.Time) {
	t.Helper()
	task, _, err := contracts.RepairTrialInputs()
	if err != nil {
		t.Fatal(err)
	}
	digest, err := contracts.Digest(task)
	if err != nil {
		t.Fatal(err)
	}
	var owner contracts.LocalHandoffOptIn
	first := contracts.LocalHandoffOptIn{Version: 1, Mode: contracts.HandoffOriginalOnly}
	paired := contracts.LocalHandoffOptIn{Version: 1, Mode: contracts.HandoffOriginalAndCorrected}

	fixture := func(opt contracts.LocalHandoffOptIn) (Snapshot, contracts.Enrollment) {
		s, e := base, original
		s.Config.Connections = []Connection{base.Config.Connections[0]}
		s.Config.Involvement = Involvement{"repair": "automatic", "handoff": "automatic"}
		s.Config.Repositories = []Repository{base.Config.Repositories[0]}
		repo := &s.Config.Repositories[0]
		p := *repo.Release
		d := *p.Delegation
		trial := *d.Trial
		pin := *trial.Repair
		pin.LocalHandoff, pin.TaskSHA256 = opt, digest
		trial.Repair = &pin
		d.Trial = &trial
		p.Delegation = &d
		repo.Release = &p
		target := *original.Delivery
		target.RepairGrant.LocalHandoff, target.TaskSHA256 = opt, digest
		e.Delivery = &target
		e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, target)
		return s, e
	}
	t.Run("handoff policy editor", func(t *testing.T) {
		legacy, prior := fixture(owner)
		for _, v := range []any{prior.Delivery.RepairGrant, legacy.Config.Repositories[0].Release.Delegation.Trial.Repair} {
			raw, err := json.Marshal(v)
			if err != nil || bytes.Contains(raw, []byte("local_handoff")) {
				t.Fatal("legacy encoding changed", err)
			}
		}
		for _, old := range []contracts.LocalHandoffOptIn{owner, first, paired} {
			before, e := fixture(old)
			if got, err := before.LocalHandoffPolicy(e, now); err != nil || got != old {
				t.Fatal(old, got, err)
			}
			for _, next := range []contracts.LocalHandoffOptIn{owner, first, paired} {
				if next == old {
					continue
				}
				after, changed := fixture(next)
				edits, err := PreviewPolicyChanges(before, after.Config)
				if err != nil || len(edits) != 1 || edits[0].Principal != before.Config.Repositories[0].Release.PolicyEditor.Principal || verifyPolicyChanges(before, after.Config, nil) == nil {
					t.Fatalf("unsigned change %v to %v: %v", old, next, err)
				}
				if e.TaskQueue == changed.TaskQueue {
					t.Fatal("queue identity did not change")
				}
				if got, err := before.LocalHandoffPolicy(changed, now); err == nil || got != owner {
					t.Fatal("mismatched enrollment", old, next)
				}
			}
		}
	})
	for _, tc := range []struct {
		name, installation, repository string
		want                           contracts.LocalHandoffOptIn
		hold                           bool
	}{
		{"default", "", "", owner, false},
		{"ask", "ask", "automatic", owner, false},
		{"repository asks", "automatic", "ask", owner, false},
		{"automatic", "automatic", "automatic", paired, false},
		{"installation blocks", "block", "automatic", owner, true},
		{"repository blocks", "automatic", "block", owner, true},
	} {
		t.Run("handoff "+tc.name, func(t *testing.T) {
			s, e := fixture(paired)
			if tc.installation == "" {
				delete(s.Config.Involvement, "handoff")
			} else {
				s.Config.Involvement["handoff"] = tc.installation
			}
			if tc.repository != "" {
				s.Config.Repositories[0].Involvement = Involvement{"handoff": tc.repository}
			}
			got, err := s.LocalHandoffPolicy(e, now)
			if (err != nil) != tc.hold || got != tc.want {
				t.Fatal(got, err)
			}
		})
	}
	for _, other := range []string{"repair asks", "repair blocked", "no repair quota", "review asks", "review blocked"} {
		t.Run("original handoff with "+other, func(t *testing.T) {
			s, e := fixture(first)
			s.Config.Involvement["push"] = "automatic"
			switch other {
			case "repair asks":
				s.Config.Involvement["repair"] = "ask"
			case "repair blocked":
				s.Config.Involvement["repair"] = "block"
			case "no repair quota":
				s.Config.Budget = &contracts.BudgetPolicy{Installation: contracts.BudgetLimits{Warning: 80}, Providers: map[string]contracts.BudgetLimits{}, Repositories: []contracts.RepositoryBudget{}}
			case "review asks":
				s.Config.Repositories[0].Release.Delegation.Review = "ask"
			case "review blocked":
				s.Config.Repositories[0].Release.Delegation.Review = "block"
			}
			if got, err := s.LocalHandoffPolicy(e, now); err != nil || got != first {
				t.Fatal("independent original handoff", got, err)
			}
			if _, err := s.RepairWritePolicy(e, "push", now); err == nil {
				t.Fatal("local handoff granted remote authority")
			}
		})
	}
	for _, tc := range []string{"version", "unknown", "empty", "unversioned", "file", "task", "funded", "stale", "expired", "base", "held path", "disabled route"} {
		t.Run("handoff rejects "+tc, func(t *testing.T) {
			s, e := fixture(paired)
			p := s.Config.Repositories[0].Release
			pin := p.Delegation.Trial.Repair
			target := e.Delivery
			at := now
			invalidScope := true
			switch tc {
			case "version":
				pin.LocalHandoff.Version++
			case "unknown":
				pin.LocalHandoff.Mode = "all"
			case "empty":
				pin.LocalHandoff.Mode = ""
			case "unversioned":
				pin.LocalHandoff.Version = 0
			case "file":
				pin.File = "docs/trials/different.py"
			case "task":
				pin.TaskSHA256 = contracts.SHA256([]byte("other"))
			default:
				invalidScope = false
				switch tc {
				case "funded":
					target.FundedPublicTask = true
				case "stale":
					s.Revision = contracts.SHA256([]byte("replacement"))
				case "expired":
					at = e.ExpiresAt
				case "base":
					e.BaseRevision = contracts.SHA256([]byte("other"))
				case "held path":
					p.SoloHoldPaths = []string{pin.File}
				case "disabled route":
					s.Config.Connections[0].Enabled = false
				}
			}
			target.RepairGrant.LocalHandoff = pin.LocalHandoff
			target.File, target.TaskSHA256 = pin.File, pin.TaskSHA256
			e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, *target)
			if invalidScope && (s.Config.Validate() == nil || e.Validate(at) == nil) {
				t.Fatal("invalid opt-in accepted")
			}
			if got, err := s.LocalHandoffPolicy(e, at); err == nil || got != owner {
				t.Fatal(got, err)
			}
		})
	}
}
