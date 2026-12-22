package github

import (
	"context"
	"net/http"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// DraftWorkflowPair pins two distinct events for the same fixture workflow.
type DraftWorkflowPair struct {
	Push WorkflowRunTarget `json:"push"`
	Pull WorkflowRunTarget `json:"pull_request"`
}

type DraftWorkflowReport struct {
	Push WorkflowObservation `json:"push"`
	Pull WorkflowObservation `json:"pull_request"`
	Base *BaseRulesets       `json:"base_rulesets"`
}

func ObserveDraftWorkflows(ctx context.Context, e contracts.Enrollment, t Target, pair DraftWorkflowPair) (DraftWorkflowReport, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeDraftWorkflows(ctx, e, t, pair, client, apiOrigin, time.Now)
}

func observeDraftWorkflows(ctx context.Context, e contracts.Enrollment, t Target, pair DraftWorkflowPair, client *http.Client, origin string, now func() time.Time) (DraftWorkflowReport, error) {
	var report DraftWorkflowReport
	push := t
	push.DraftID, push.DraftNumber = 0, 0
	if err := validateFixturePublicationTarget(e, push); err != nil {
		return report, err
	}
	push.CheckName = "Factory fixture push"
	if pair.Push.Event != "push" || pair.Pull.Event != "pull_request" || pair.Push.RunID == pair.Pull.RunID ||
		pair.Push.WorkflowID != pair.Pull.WorkflowID || pair.Push.WorkflowPath != ".github/workflows/"+fixtureWorkflowName ||
		pair.Pull.WorkflowPath != pair.Push.WorkflowPath || pair.Push.RunnerLabel != "ubuntu-24.04" || pair.Pull.RunnerLabel != pair.Push.RunnerLabel {
		return report, contracts.Reject(contracts.CodeInvalid, "supply distinct push and pull_request runs of the same reviewed fixture workflow")
	}
	if err := pair.Push.validate(e, push); err != nil {
		return report, err
	}
	if err := pair.Pull.validate(e, t); err != nil {
		return report, err
	}
	var err error
	report.Push, err = observeWorkflow(ctx, e, push, pair.Push, client, origin, now)
	if err != nil {
		return DraftWorkflowReport{}, err
	}
	report.Pull, err = observeWorkflow(ctx, e, t, pair.Pull, client, origin, now)
	if err != nil {
		return DraftWorkflowReport{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	report.Base = readBaseRulesets(ctx, &probe{client: client, origin: origin, now: now}, "/repos/"+t.Owner+"/"+t.Repository, t)
	return report, nil
}
