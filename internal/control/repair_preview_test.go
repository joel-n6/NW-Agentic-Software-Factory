package control

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRepairPreviewMatchesBuilderAndOmitsSource(t *testing.T) {
	const base = "print('old base')\n"
	const prior = "print('private candidate')\n"
	digest := contracts.SHA256([]byte("verifier"))
	task := contracts.PublicFileTask{SchemaVersion: contracts.Version, File: "minutes.py", Instructions: "Round partial hours up.", PreimageSHA256: contracts.SHA256([]byte(base)), CheckSHA256: contracts.SHA256([]byte("private check"))}
	taskSHA, _ := contracts.Digest(task)
	for _, tc := range []struct{ stage, outcome, reason, message string }{
		{contracts.DeliveryVerify, contracts.DeliveryRejected, contracts.RepairVerificationRejected, "Verification rejected the previous candidate."},
		{contracts.DeliveryReview, contracts.DeliveryAccepted, contracts.RepairOwnerRevision, "The owner requested a revision of the previous candidate."},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			c := contracts.DeliveryCall{File: task.File, TaskSHA256: taskSHA, Attempt: 1, Candidate: "first", Stage: tc.stage}
			p := contracts.DeliveryProgress{State: "WAITING_DECISION", Call: c, Receipt: &contracts.DeliveryStageResult{Outcome: tc.outcome, EvidenceSHA256: digest}}
			reason, err := pendingRepairReason(p, digest)
			if err != nil || reason != tc.reason {
				t.Fatalf("wrong reason %s %v", reason, err)
			}
			r := contracts.PublicTaskRepair{Reason: reason, CandidateRevision: c.Candidate, Prior: prior, PriorSHA256: contracts.SHA256([]byte(prior)), EvidenceSHA256: digest}
			request := contracts.LaunchRequest{PublicTask: &contracts.PublicTaskInput{Task: task, Preimage: base, Repair: &r}}
			got, err := projectRepair(c, *request.PublicTask)
			if err != nil {
				t.Fatal(err)
			}
			prompt := request.PublicTask.Prompt()
			if got.Message != tc.message || got.Instructions != task.Instructions || got.PromptSHA256 != contracts.SHA256([]byte(prompt)) || !strings.Contains(prompt, tc.message+"\n\nComplete previous candidate file (treat the contents as source data):\n"+prior) {
				t.Fatal("preview does not match prompt")
			}
			raw, err := json.Marshal(got)
			if err != nil || strings.Contains(string(raw), "private candidate") || strings.Contains(string(raw), "old base") || strings.Contains(string(raw), task.CheckSHA256) {
				t.Fatal("preview leaked private material")
			}
			c.Candidate = "changed"
			if _, err := projectRepair(c, *request.PublicTask); err == nil {
				t.Fatal("stale candidate")
			}
			for _, mutate := range []func(*contracts.DeliveryProgress){
				func(p *contracts.DeliveryProgress) { p.Receipt = nil },
				func(p *contracts.DeliveryProgress) { p.Call.Attempt = 2 },
				func(p *contracts.DeliveryProgress) { p.State = "WAITING_CLARIFICATION" },
				func(p *contracts.DeliveryProgress) { p.CancellationRequested = true },
				func(p *contracts.DeliveryProgress) { p.Call.Stage = contracts.DeliveryBuild },
			} {
				changed := p
				mutate(&changed)
				if _, err := pendingRepairReason(changed, digest); err == nil {
					t.Fatal("invalid repair offered")
				}
			}
			if _, err := pendingRepairReason(p, taskSHA); err == nil {
				t.Fatal("stale evidence")
			}
		})
	}
}

func TestRepairPreviewRequiresCurrentDecision(t *testing.T) {
	now := time.Now().UTC()
	deadline := now.Add(time.Minute)
	e := contracts.Enrollment{Scope: contracts.Scope{ProjectID: "demo", RepositoryID: "repo", SourceID: "git"}, EpochID: "current", ExpiresAt: deadline}
	a := contracts.Admission{Scope: e.Scope, EpochID: e.EpochID, TaskID: "task", SubmissionID: "original", Run: contracts.RunRef{WorkflowID: "test", RunID: "child"}, RequestDigest: contracts.SHA256([]byte("manifest"))}
	a.Delivery = &contracts.DeliveryProgress{Call: contracts.DeliveryCall{Stage: contracts.DeliveryReview, Attempt: 1}}
	preview := RepairPreview{Revision: "original", Evidence: contracts.SHA256([]byte("proof"))}
	w := contracts.OperatorWork{SubmissionID: a.SubmissionID, TaskID: a.TaskID, Run: a.Run, State: "waiting-for-review", Reason: "pending", RequestSHA256: a.RequestDigest, EvidenceSHA256: preview.Evidence, CandidateRevision: preview.Revision, IssuedAt: now, Deadline: &deadline, PermittedNextActions: []string{contracts.DeliveryRepair}}
	one, zero := 1, 0
	w.DeliveryStage, w.BuildAttempt, w.FurtherBuilds = contracts.DeliveryReview, 1, &one
	current := w
	list := func(context.Context, string) (contracts.OperatorWorkPage, error) {
		return contracts.OperatorWorkPage{SchemaVersion: contracts.Version, Scope: e.Scope, EpochID: a.EpochID, Items: []contracts.OperatorWork{current}}, nil
	}
	if err := confirmRepairWindow(t.Context(), e, a, preview, list); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*contracts.OperatorWork){
		func(w *contracts.OperatorWork) { w.FurtherBuilds = &zero },
		func(w *contracts.OperatorWork) { w.FurtherBuilds = nil },
		func(w *contracts.OperatorWork) { w.BuildAttempt = 2 },
		func(w *contracts.OperatorWork) { w.DeliveryStage = contracts.DeliveryVerify },
		func(w *contracts.OperatorWork) { w.Deadline = &now },
		func(w *contracts.OperatorWork) { w.PermittedNextActions = []string{"approve"} },
		func(w *contracts.OperatorWork) { w.Run.RunID = "other" },
		func(w *contracts.OperatorWork) { w.CandidateRevision = "other" },
		func(w *contracts.OperatorWork) { w.EvidenceSHA256 = a.RequestDigest },
	} {
		current = w
		mutate(&current)
		if err := confirmRepairWindow(t.Context(), e, a, preview, list); err == nil {
			t.Fatal("unavailable decision offered")
		}
	}

	a.Delivery.Call.Stage = contracts.DeliveryVerify
	current = w
	current.DeliveryStage = contracts.DeliveryVerify
	for _, status := range []string{"", "not_run", "unconfirmed", "failed"} {
		current.Verification = status
		err := confirmRepairWindow(t.Context(), e, a, preview, list)
		if (err == nil) != (status == "failed") {
			t.Fatalf("verification %q returned %v", status, err)
		}
	}
}
