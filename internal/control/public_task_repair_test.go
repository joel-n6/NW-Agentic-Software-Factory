package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
)

func TestNativeRepairRefusesStaleOrSwappedPriorBeforeAdmission(t *testing.T) {
	digest := contracts.SHA256([]byte("reviewed evidence"))
	base := "print(1)\n"
	task := contracts.PublicFileTask{SchemaVersion: contracts.Version, File: "minutes.py",
		PreimageSHA256: contracts.SHA256([]byte(base)), Instructions: "Round up.", CheckSHA256: digest}
	taskDigest, _ := contracts.Digest(task)
	now := time.Now().UTC()
	step := contracts.DeliveryCall{Scope: contracts.Scope{ProjectID: "demo", RepositoryID: "sample", SourceID: "git"},
		Run:           contracts.RunRef{WorkflowID: "workflow", RunID: "same-child"},
		RequestSHA256: digest, ConfigSHA256: digest, BaseRevision: "base", File: task.File, TaskSHA256: taskDigest,
		Stage: contracts.DeliveryBuild, Attempt: 2, IssuedAt: now.Add(-time.Second), Deadline: now.Add(time.Minute),
		Predecessor: digest, Candidate: "previous-candidate", RepairReason: contracts.RepairVerificationRejected}
	step.Decision = &contracts.DeliveryDecision{ID: "owner-repair", Action: contracts.DeliveryRepair,
		Run: step.Run, RequestSHA256: step.RequestSHA256, Candidate: step.Candidate, EvidenceSHA256: step.Predecessor}
	ref := deliveryLaunch(step, "builder")
	prior := "print(2)\n"
	approved := contracts.PublicTaskRepair{Reason: step.RepairReason, CandidateRevision: step.Candidate,
		EvidenceSHA256: step.Predecessor, PriorSHA256: contracts.SHA256([]byte(prior)), Prior: prior}
	input := contracts.PublicTaskInput{Task: task, Preimage: base, Repair: &approved}
	profile := lima.PublicTaskNativeProfileSHA256()
	request := contracts.LaunchRequest{SchemaVersion: contracts.Version, Ref: ref, Kind: contracts.KindPublicTaskCodex,
		RunnerID: "runner", BootID: "boot", IssuedAt: step.IssuedAt, Deadline: step.Deadline, OutputLimit: 4096,
		ProfileSHA256: profile, Prepared: &contracts.PreparedProfile{ManifestSHA256: digest, SubjectRevision: "subject", ConfigSHA256: digest},
		PolicySHA256: policy.Digest(), PublicTask: &input}
	journal, plans := clampPrivateRoot(t), clampPrivateRoot(t)
	calls := 0
	n := clampNative{config: lima.WorkerConfig{StateRoot: journal, NativeProfileSHA256: profile},
		target: contracts.WorkerTarget{RunnerID: request.RunnerID, BootID: request.BootID}, plans: plans, task: &task,
		repair: func(_ context.Context, got contracts.DeliveryCall) (contracts.PublicTaskRepair, error) {
			calls++
			if got.Candidate != step.Candidate || got.Predecessor != step.Predecessor {
				t.Fatal("stale identity passed local validation")
			}
			return approved, nil
		}}
	key, _ := contracts.Digest(ref)
	if got, err := n.CheckPlan(t.Context(), step, ref); err != nil || got != "" {
		t.Fatalf("missing plan should wait, got %q: %v", got, err)
	}
	for _, tc := range []struct {
		name, message string
		mutate        func(*contracts.PublicTaskRepair)
		calls         int
	}{
		{"stale candidate", "native repair differs from the scheduled candidate and decision", func(r *contracts.PublicTaskRepair) { r.CandidateRevision = "foreign-candidate" }, 0},
		{"foreign evidence", "native repair differs from the scheduled candidate and decision", func(r *contracts.PublicTaskRepair) { r.EvidenceSHA256 = r.PriorSHA256 }, 0},
		{"swapped prior, rehashed", "repair input differs from the retained prior proposal", func(r *contracts.PublicTaskRepair) {
			r.Prior = "print(3)\n"
			r.PriorSHA256 = contracts.SHA256([]byte(r.Prior))
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls = 0
			modified := approved
			tc.mutate(&modified)
			r := request
			selected := input
			selected.Repair = &modified
			r.PublicTask = &selected
			if err := r.Validate(); err != nil {
				t.Fatalf("test must reach the approval boundary: %v", err)
			}
			plan := ClampNativePlan{SchemaVersion: contracts.Version, Call: step, Request: r, BaseSHA256: task.PreimageSHA256,
				PromptSHA256: contracts.SHA256([]byte(selected.Prompt()))}
			raw, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(plans, key+".json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			var rejected *contracts.Error
			if _, err := n.Proposal(t.Context(), step, ref, contracts.DeliveryStart, ""); !errors.As(err, &rejected) ||
				rejected.Code != contracts.CodeConflict || rejected.Message != tc.message || calls != tc.calls {
				t.Fatalf("wrong admission refusal: %v (prior reads %d)", err, calls)
			}
			entries, err := os.ReadDir(journal)
			if err != nil || len(entries) != 0 {
				t.Fatal("rejected repair created launch state")
			}
		})
	}
	t.Run("changed approved plan", func(t *testing.T) {
		invocation, err := request.Invocation()
		if err != nil {
			t.Fatal(err)
		}
		plan := ClampNativePlan{SchemaVersion: contracts.Version, Call: step, Request: request,
			BaseSHA256: task.PreimageSHA256, PromptSHA256: contracts.SHA256([]byte(input.Prompt())),
			Grant: policy.Grant{GrantID: "original", Binding: policy.Binding{RequestSHA256: invocation.RequestDigest},
				NotBefore: step.IssuedAt, ExpiresAt: step.Deadline}}
		save := func() {
			t.Helper()
			raw, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(plans, key+".json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		save()
		want, _ := contracts.Digest(plan)
		got, err := n.CheckPlan(t.Context(), step, ref)
		if err != nil || got != want {
			t.Fatalf("exact prepared plan did not produce its digest: %s %v", got, err)
		}
		plan.Grant.GrantID = "changed"
		save()
		var rejected *contracts.Error
		_, err = n.Proposal(t.Context(), step, ref, contracts.DeliveryStart, got)
		if !errors.As(err, &rejected) || rejected.Code != contracts.CodeConflict ||
			rejected.Message != "private plan changed before the approved start" {
			t.Fatalf("a changed plan reached dispatch: %v", err)
		}
		if entries, err := os.ReadDir(journal); err != nil || len(entries) != 0 {
			t.Fatal("private plan check or refusal created launch state")
		}
	})

}
