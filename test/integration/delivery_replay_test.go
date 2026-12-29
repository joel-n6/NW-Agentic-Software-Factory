//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

const deliveryReplayCapture = "FACTORY_TEST_DELIVERY_REPLAY_CAPTURE"

func verifyDeliveryReplay(t *testing.T, events *historypb.History) {
	t.Helper()
	if len(events.GetEvents()) == 0 {
		t.Fatal("recorded delivery history has no events")
	}
	started := events.GetEvents()[0].GetWorkflowExecutionStartedEventAttributes()
	if started.GetWorkflowId() == "" || started.GetOriginalExecutionRunId() == "" {
		t.Fatal("recorded delivery history has no original workflow identity")
	}
	// Delivery verifies its own workflow identity before scheduling activities.
	// The SDK replayer otherwise substitutes a synthetic workflow ID.
	options := worker.ReplayWorkflowHistoryOptions{OriginalExecution: workflow.Execution{
		ID: started.GetWorkflowId(), RunID: started.GetOriginalExecutionRunId(),
	}}
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(workflows.Admission, workflow.RegisterOptions{Name: workflows.AdmissionWorkflow})
	replayer.RegisterWorkflowWithOptions(workflows.Delivery, workflow.RegisterOptions{Name: workflows.DeliveryWorkflow})
	if err := replayer.ReplayWorkflowHistoryWithOptions(quietLogger, events, options); err != nil {
		t.Fatal("recorded delivery history is incompatible:", err)
	}
}

func captureDeliveryReplay(t *testing.T, name string, events *historypb.History) {
	t.Helper()
	captureDeliveryReplayIn(t, filepath.Base(t.Name()), name, events)
}

func captureDeliveryReplayIn(t *testing.T, directory, name string, events *historypb.History) {
	t.Helper()
	root := os.Getenv(deliveryReplayCapture)
	if root == "" {
		return
	}
	if !filepath.IsAbs(root) {
		t.Fatal("delivery replay capture requires an absolute path")
	}
	dir := filepath.Join(root, directory)
	if name == "pending-delivery" {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, name+".pb")
	data, err := events.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReplayDeliveryHistories(t *testing.T) {
	root := os.Getenv("FACTORY_TEST_DELIVERY_REPLAY_INPUT")
	if root == "" {
		t.Skip("supply a private directory of synthetic delivery histories")
	}
	if !filepath.IsAbs(root) {
		t.Fatal("delivery replay requires an absolute path")
	}
	for _, variant := range []string{"with-clarification", "without-clarification"} {
		clarifications := 0
		if variant == "with-clarification" {
			clarifications++
		}
		for _, fixture := range []struct {
			name, workflow string
			completions    int
			ownerUpdates   int
			activities     int
			handoffs       int
		}{
			{"admission-after-handoff", workflows.AdmissionWorkflow, 0, 1, 0, 1},
			{"pending-delivery", workflows.DeliveryWorkflow, 0, clarifications, 4, 0},
			{"completed-delivery", workflows.DeliveryWorkflow, 1, clarifications + 1, 6, 0},
		} {
			t.Run(variant+"/"+fixture.name, func(t *testing.T) {
				events := loadReplayHistory(t, filepath.Join(root, variant, fixture.name+".pb"), fixture.workflow)
				for event, expected := range map[enumspb.EventType]int{
					enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED:        fixture.completions,
					enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_COMPLETED: fixture.ownerUpdates,
					enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED:             fixture.activities,
					enumspb.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_COMPLETED:  fixture.handoffs,
				} {
					if got := count(events, event); got != expected {
						t.Errorf("%s count is %d, expected %d", event, got, expected)
					}
				}
				verifyDeliveryReplay(t, events)
			})
		}
	}
}

func loadReplayHistory(t *testing.T, path, workflowName string) *historypb.History {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var events historypb.History
	if err := events.Unmarshal(data); err != nil {
		t.Fatal(err)
	}
	history := events.GetEvents()
	if len(history) == 0 || history[0].GetWorkflowExecutionStartedEventAttributes().GetWorkflowType().GetName() != workflowName {
		t.Fatalf("expected a %s history", workflowName)
	}
	return &events
}

// Replay the three captured histories with the workflow implementation from
// the proposed release. Replay schedules no activities or external effects.
func TestReplayDraftRepairHistories(t *testing.T) {
	root := os.Getenv("FACTORY_TEST_DRAFT_REPAIR_REPLAY_INPUT")
	if root == "" {
		t.Skip("supply the private TestColdDraftRepairRestore capture directory")
	}
	if !filepath.IsAbs(root) {
		t.Fatal("repair replay requires an absolute path")
	}
	for _, fixture := range []struct{ name, workflow string }{
		{"admission-after-draft-repair", workflows.AdmissionWorkflow},
		{"original-delivery", workflows.DeliveryWorkflow},
		{"successor-delivery", workflows.DeliveryWorkflow},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			events := loadReplayHistory(t, filepath.Join(root, fixture.name+".pb"), fixture.workflow)
			if fixture.workflow == workflows.AdmissionWorkflow {
				if count(events, enumspb.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_COMPLETED) != 2 {
					t.Fatal("expected both completed children in the admission history")
				}
			} else if count(events, enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED) != 1 {
				t.Fatal("expected a completed delivery child")
			}
			verifyDeliveryReplay(t, events)
		})
	}
}
