package control

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
)

func TestRepairRouting(t *testing.T) {
	for _, scenario := range []string{"green", "orphan advance", "quota", "uncertain signing", "wrong lineage", "changed CI", "changed head", "concurrent child", "expiry", "rejected update", "lost reply", "pending", contracts.DeliveryWaitingPlan, "WAITING_CLARIFICATION", "WAITING_DECISION", "unknown child", "failed", "lost CI record", "other correction", "second failure", "success"} {
		t.Run(scenario, func(t *testing.T) {
			j, e, p, plan, now := advanceFixture(t)
			child := restoredChildFixture(p, plan)
			first := github.DraftCI{Pull: p.Pull, PublicationSHA256: plan.Publication, ChecksSHA256: contracts.SHA256([]byte("ci")), Failure: child.DraftRepair.Feedback}
			switch scenario {
			case "green", "orphan advance", "uncertain signing", "concurrent child":
				first.Failure = contracts.DraftRepairFeedback{}
			}
			plan.Decision, _ = contracts.Digest(*child.DraftRepair)
			if scenario == "orphan advance" {
				if err := j.record("intent-advance", plan); err != nil {
					t.Fatal(err)
				}
			}
			stop := errors.New("hold")
			reserved := false
			opens, requests, advances := 0, 0, 0
			ops := draftRoute{
				now: func() time.Time { return now },
				status: func() (contracts.Admission, error) {
					if scenario == "wrong lineage" {
						return contracts.Admission{}, contracts.Reject(contracts.CodeMissingLineage, "different original")
					}
					if reserved {
						return child, nil
					}
					return contracts.Admission{}, contracts.Reject(contracts.CodeMissingLineage, workflows.DraftRepairUnreservedReason)
				},
				open: func() (repairPublication, error) {
					opens++
					if reserved {
						t.Fatal("replayed original after reservation")
					}
					return p, nil
				},
				observe: func(id contracts.ReviewPullIdentity, pin string) (github.DraftCI, error) {
					if id != p.Pull || pin != plan.Publication {
						t.Fatal("wrong original")
					}
					switch scenario {
					case "quota":
						return first, stop
					case "changed head":
						first.Pull.Head = plan.Successor
					case "concurrent child":
						reserved = true
					case "expiry":
						now = e.ExpiresAt
					}
					return first, nil
				},
				untouched: func() error {
					if scenario == "uncertain signing" {
						return stop
					}
					return nil
				},
				request: func() (contracts.Admission, error) {
					requests++
					if err := j.confirmFirstCI(first, false); err != nil {
						t.Fatal("missing frozen observation", err)
					}
					if scenario == "changed CI" || scenario == "rejected update" {
						return contracts.Admission{}, stop
					}
					reserved = true
					if scenario == "lost reply" {
						return contracts.Admission{}, stop
					}
					waiting := child
					waiting.State = "RUNNING"
					return waiting, nil
				},
				advance: func(got repairAdvancePlan) error {
					advances++
					if got != plan {
						t.Fatal("wrong update plan")
					}
					if scenario == "second failure" {
						return errRepairExhausted
					}
					return nil
				},
			}
			run := func() (contracts.ReviewPullIdentity, error) { return j.routeDraft(t.Context(), e, p.Draft, ops) }
			id, err := run()
			empty := contracts.ReviewPullIdentity{}
			if scenario == "green" {
				if err != nil || id != p.Pull || requests != 0 || advances != 0 {
					t.Fatal(id, err)
				}
				return
			}
			if err == nil || id != empty || advances != 0 {
				t.Fatal("premature review", id, err)
			}
			switch scenario {
			case "wrong lineage", "orphan advance", "quota", "uncertain signing", "concurrent child", "expiry", "changed head":
				if requests != 0 || scenario == "wrong lineage" && opens != 0 {
					t.Fatal("unexpected publication or request")
				}
				return
			case "rejected update":
				if !errors.Is(err, stop) {
					t.Fatal(err)
				}
				return
			case "changed CI":
				first.Failure = contracts.DraftRepairFeedback{}
			case "failed":
				child.State = "FAILED"
			case "pending":
				child.State = "RUNNING"
			case contracts.DeliveryWaitingPlan, "WAITING_CLARIFICATION", "WAITING_DECISION":
				child.Artifact = nil
				child.State, child.Delivery.State = scenario, scenario
				child.Delivery.Call.Decision = nil
				child.Delivery.Call.Stage = contracts.DeliveryReview
				if scenario == contracts.DeliveryWaitingPlan {
					child.Delivery.Call.Stage = contracts.DeliveryBuild
					child.Delivery.Receipt = nil
				}
			case "unknown child":
				child.State = "UNKNOWN"
			case "lost CI record":
				if err := os.Remove(j.path("original-ci")); err != nil {
					t.Fatal(err)
				}
			case "other correction":
				child.DraftRepair.Feedback.EvidenceID = "changed"
				*child.Delivery.Call.DraftRepair = *child.DraftRepair
				plan.Decision, _ = contracts.Digest(*child.DraftRepair)
			}
			j = trialJournal{dir: j.dir, scope: j.scope, output: j.output}
			id, err = run()
			if requests != 1 || reserved && opens != 1 {
				t.Fatalf("opens %d requests %d", opens, requests)
			}
			switch scenario {
			case "success", "lost reply":
				expected := p.Pull
				expected.Head = plan.Successor
				if advances != 1 || id != expected || err != nil {
					t.Fatal(id, err)
				}
			case "second failure":
				if advances != 1 || id != empty || !errors.Is(err, errRepairExhausted) {
					t.Fatal(id, err)
				}
			default:
				if advances != 0 || id != empty || err == nil {
					t.Fatal(id, err)
				}
				switch scenario {
				case "pending", contracts.DeliveryWaitingPlan, "WAITING_CLARIFICATION", "WAITING_DECISION":
					if !errors.Is(err, errRepairPending) {
						t.Fatalf("expected the reserved correction to remain pending, got %v", err)
					}
					// Only the restored handoff may advance the original PR.
					child = restoredChildFixture(p, plan)
					got, err := run()
					expected := p.Pull
					expected.Head = plan.Successor
					if err != nil || got != expected || advances != 1 || opens != 1 || requests != 1 {
						t.Fatalf("resume: %v, %d advances, %d opens, %d requests", err, advances, opens, requests)
					}
				case "unknown child":
					if !errors.Is(err, errRepairJournal) {
						t.Fatal("unknown child was treated as a resumable decision", err)
					}
				}
			}
		})
	}
}
