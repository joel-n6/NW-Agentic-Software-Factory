package control

import (
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"
)

func TestServiceHandoffWorkerBindsInstalledActivity(t *testing.T) {
	c, _ := testController(t)
	cfg := ClampDeliveryConfig{ProviderSettingsRoot: t.TempDir(), CandidateRoot: t.TempDir()}
	opt := contracts.LocalHandoffOptIn{Version: 1, Mode: contracts.HandoffOriginalOnly}
	cfg.RepairGrant.LocalHandoff = opt
	c.enrollment.Delivery = &contracts.DeliveryTarget{RepairGrant: cfg.RepairGrant}
	if c.handoffWorker(cfg) != nil {
		t.Fatal("uninstalled worker accepted service handoff")
	}
	c.installation = &Installation{ID: contracts.SHA256([]byte("installation"))}
	without := cfg
	without.ProviderSettingsRoot = ""
	if c.handoffWorker(without) != nil {
		t.Fatal("missing settings allowed service handoff")
	}
	without = cfg
	without.RepairGrant.LocalHandoff = contracts.LocalHandoffOptIn{}
	if c.handoffWorker(without) != nil {
		t.Fatal("owner-only configuration registered service handoff")
	}
	w, ok := c.handoffWorker(cfg).(handoffWorker)
	if !ok || w.settings != cfg.ProviderSettingsRoot || w.candidates != cfg.CandidateRoot {
		t.Fatal("worker did not capture the enrolled roots")
	}
	run := contracts.RunRef{WorkflowID: "delivery", RunID: "child"}
	info := activity.Info{WorkflowType: &workflow.Type{Name: workflows.DeliveryWorkflow}, TaskQueue: c.taskQueue(),
		WorkflowExecution: workflow.Execution{ID: run.WorkflowID, RunID: run.RunID}, Namespace: c.enrollment.Namespace,
		ActivityType: activity.Type{Name: workflows.DeliveryActivity}}
	if !w.matchesActivity(info, workflows.DeliveryActivity, run) {
		t.Fatal("bound activity was rejected")
	}
	for name, alter := range map[string]func(*activity.Info){
		"namespace":          func(i *activity.Info) { i.Namespace += "-old" },
		"queue":              func(i *activity.Info) { i.TaskQueue += "-other" },
		"no parent workflow": func(i *activity.Info) { i.WorkflowType = nil },
		"workflow type":      func(i *activity.Info) { i.WorkflowType = &workflow.Type{Name: workflows.AdmissionWorkflow} },
		"different workflow": func(i *activity.Info) { i.WorkflowExecution.ID += "-other" },
		"different child":    func(i *activity.Info) { i.WorkflowExecution.RunID += "-other" },
		"activity":           func(i *activity.Info) { i.ActivityType.Name = workflows.WriteEvidenceActivity },
		"local":              func(i *activity.Info) { i.IsLocalActivity = true },
	} {
		altered := info
		alter(&altered)
		if w.matchesActivity(altered, workflows.DeliveryActivity, run) {
			t.Errorf("accepted alternate %s", name)
		}
	}
}

func TestServiceHandoffBindsFinalizationToTheCompleteDocument(t *testing.T) {
	c, m := testController(t)
	m.Message = "approved"
	digest, _ := contracts.Digest(m)
	in := contracts.FixtureInput{Enrollment: c.enrollment, Manifest: m, RequestDigest: digest}
	run := contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "child"}
	p := contracts.DeliveryProgress{State: "FINALIZING", Call: contracts.DeliveryCall{Run: run,
		ServiceHandoff: &contracts.LocalHandoffDecision{Signature: "accepted"}},
		Receipt: &contracts.DeliveryStageResult{Candidate: "approved"}}
	a := contracts.Admission{State: p.State, Delivery: &p, Run: run}
	final := p
	final.State = "SUCCEEDED"
	doc := contracts.EvidenceDocument{SchemaVersion: contracts.Version, Scope: m.Scope, EpochID: m.EpochID,
		TaskID: m.TaskID, SubmissionID: m.SubmissionID, RequestDigest: digest, BaseRevision: m.BaseRevision,
		AttemptID: contracts.DeliveryAttemptID, Message: m.Message, Run: run, Delivery: &final}
	if !matchesFinalHandoff(in, a, doc) {
		t.Fatal("exact finalization was rejected")
	}
	for name, alter := range map[string]func(*contracts.EvidenceDocument){
		"message":    func(d *contracts.EvidenceDocument) { d.Message = "changed" },
		"run":        func(d *contracts.EvidenceDocument) { d.Run.RunID = "replacement" },
		"submission": func(d *contracts.EvidenceDocument) { d.SubmissionID = "other" },
		"decision":   func(d *contracts.EvidenceDocument) { d.Delivery.Call.ServiceHandoff = nil },
		"receipt": func(d *contracts.EvidenceDocument) {
			d.Delivery.Receipt = &contracts.DeliveryStageResult{Candidate: "changed"}
		},
		"clarification": func(d *contracts.EvidenceDocument) { d.Delivery.Clarifications = []contracts.ClarificationReceipt{{}} },
	} {
		d := doc
		progress := final
		d.Delivery = &progress
		alter(&d)
		if matchesFinalHandoff(in, a, d) {
			t.Errorf("accepted changed %s", name)
		}
	}
	p.CancellationRequested = true
	if matchesFinalHandoff(in, a, doc) {
		t.Fatal("accepted cancelled handoff")
	}
	p.CancellationRequested = false
	p.State, a.State = "UNKNOWN", "UNKNOWN"
	if matchesFinalHandoff(in, a, doc) {
		t.Fatal("accepted unconfirmed handoff")
	}
}
