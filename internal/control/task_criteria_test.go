package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func checkCriteria(t *testing.T, source contracts.Enrollment, cfg ClampDeliveryConfig, m contracts.Manifest) {
	task := *cfg.Task
	cfg.Task = &task
	check := *cfg.Verifier.PythonCheck
	check.Cases = []contracts.PythonCLICase{{Stdin: "61\n", ExpectedStdout: "2\n"}}
	cfg.Verifier.PythonCheck = &check
	digest, err := check.Digest()
	if err != nil {
		t.Fatal(err)
	}
	task.CheckSHA256 = digest
	task.Instructions = "Convert minutes to hours."
	m.SourceURI = ""
	bind := func() contracts.Enrollment {
		e, err := BindClampDelivery(source, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := bind()
	before, err := InspectDeliveryPreRun(t.Context(), e, cfg, m, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const rounding = "Round partial hours up."
	c := TaskCriteria{SchemaVersion: contracts.Version, Scope: e.Scope, TaskID: m.TaskID, BaseRevision: e.BaseRevision, File: task.File, Route: before.Builder.Route, CheckSHA256: digest, Behavior: task.Instructions, Boundaries: []BoundaryCriterion{{Rule: rounding, Case: 1}}}
	preview := func(c TaskCriteria) DeliveryPreRun {
		got, err := InspectTaskCriteria(t.Context(), e, cfg, m, c)
		if err != nil {
			t.Fatal(err)
		}
		if got.Criteria == nil || got.Criteria.TaskSHA256 != e.Delivery.TaskSHA256 || !contracts.IsDigest(got.Criteria.SHA256) {
			t.Fatal("missing task binding")
		}
		return got
	}
	hold := func(c TaskCriteria, want ...string) {
		got := preview(c)
		if got.Criteria.InputsSHA256 != "" || got.State != "criteria_hold" || got.NextDecision != "resolve_criteria_before_submission" || !reflect.DeepEqual(got.Criteria.Gaps, want) {
			t.Fatalf("expected %v, got %+v", want, got)
		}
	}
	hold(c, "boundary_rule_or_case")
	task.Instructions += "\n" + rounding
	if _, err := InspectTaskCriteria(t.Context(), e, cfg, m, c); err == nil {
		t.Fatal("changed task accepted under old enrollment")
	}
	e = bind()
	stale := c
	stale.BaseRevision = "older"
	hold(stale, "base_revision")
	stale = c
	stale.Scope.RepositoryID += "other"
	stale.CheckSHA256 = "other"
	stale.Route = "other"
	stale.File = "other"
	stale.Behavior = "private sentinel"
	stale.Boundaries = nil
	hold(stale, "task_identity", "candidate_file", "builder_route", "private_check", "behavior", "boundary_rules")
	data, err := json.Marshal(preview(stale))
	if err != nil || strings.Contains(string(data), "private sentinel") || strings.Contains(string(data), "expected_stdout") {
		t.Fatal("unsafe preview")
	}
	stale = c
	stale.Boundaries = []BoundaryCriterion{{Rule: rounding, Case: 2}}
	hold(stale, "boundary_rule_or_case")
	for _, uri := range []string{"", "https://github.com/example/project/issues/1", "beads:nwaf-example"} {
		m.SourceURI = uri
		if uri != "" {
			hold(c, "source_reference")
		}
		c.SourceURI = uri
		got := preview(c)
		pin := got.Criteria.InputsSHA256
		if !contracts.IsDigest(pin) {
			t.Fatal("missing review pin")
		}
		for range 2 {
			if err := RecheckTaskCriteria(t.Context(), e, cfg, m, c, pin); err != nil {
				t.Fatal(err)
			}
		}
		changed := m
		changed.SubmissionID = "another-submission"
		if _, err := InspectTaskCriteria(t.Context(), e, cfg, changed, c); err != nil {
			t.Fatal(err)
		}
		if err := RecheckTaskCriteria(t.Context(), e, cfg, changed, c, pin); err == nil {
			t.Fatal("accepted changed manifest")
		}
		gap := c
		gap.Boundaries = nil
		if err := RecheckTaskCriteria(t.Context(), e, cfg, m, gap, pin); err == nil {
			t.Fatal("accepted incomplete checklist")
		}
		if err := RecheckTaskCriteria(t.Context(), e, cfg, m, c, got.Criteria.SHA256); err == nil {
			t.Fatal("checklist digest alone accepted")
		}
		if got.State != before.State || len(got.Criteria.Gaps) != 0 || !reflect.DeepEqual(got.Criteria, preview(c).Criteria) {
			t.Fatalf("unexpected corrected preview %+v", got)
		}
	}
	t.Run("dispatch rechecks the reviewed public task", func(t *testing.T) {
		if err := RecheckTaskCriteria(t.Context(), e, cfg, m, c, preview(c).Criteria.InputsSHA256); err != nil {
			t.Fatal(err)
		}
		request, err := contracts.Digest(m)
		if err != nil {
			t.Fatal(err)
		}
		issued := time.Now().UTC()
		call := contracts.DeliveryCall{
			Scope: e.Scope, Run: contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "01234567-0123-4123-8234-0123456789ab"},
			RequestSHA256: request, ConfigSHA256: e.Delivery.ConfigSHA256, BaseRevision: e.BaseRevision,
			File: task.File, TaskSHA256: e.Delivery.TaskSHA256, Stage: contracts.DeliveryBuild, Attempt: 1,
			IssuedAt: issued, Deadline: issued.Add(time.Minute),
		}
		step := contracts.DeliveryStep{Call: call, Action: contracts.DeliveryStart}
		reached := errors.New("reached test builder")
		calls := 0
		builder := clampBuilderFunc(func(_ context.Context, _ contracts.DeliveryCall, _ contracts.LaunchRef, action string) (ClampProposal, error) {
			if action != contracts.DeliveryStart {
				t.Fatalf("unexpected builder action %q", action)
			}
			calls++
			return ClampProposal{}, reached
		})
		d := ClampDelivery{Enrollment: e, CandidateRoot: clampPrivateRoot(t), Builder: builder}
		for _, change := range []func(*contracts.PublicFileTask){
			func(v *contracts.PublicFileTask) { v.Instructions += " Round down instead." },
			func(v *contracts.PublicFileTask) { v.CheckSHA256 = contracts.SHA256([]byte("different check")) },
			func(v *contracts.PublicFileTask) { v.File = "other.py" },
		} {
			changed := task
			change(&changed)
			d.Task = &changed
			_, err := d.Advance(t.Context(), step)
			expectCode(t, err, contracts.CodeConflict)
			if calls != 0 {
				t.Fatal("changed task reached the builder")
			}
		}
		d.Task = &task
		if _, err := d.Advance(t.Context(), step); !errors.Is(err, reached) || calls != 1 {
			t.Fatalf("unchanged task reached builder %d times: %v", calls, err)
		}
	})
	cfg.ProviderSettingsRoot = clampPrivateRoot(t)
	settings := providerconfig.Empty()
	settings.Connections = []providerconfig.Connection{
		{ID: "first", RouteID: providerconfig.SyntheticRoute, Enabled: true},
		{ID: "second", RouteID: providerconfig.SyntheticRoute, Enabled: true},
	}
	settings.Repositories = []providerconfig.Repository{{Scope: e.Scope, Allowed: []string{"first", "second"}, Selection: "first"}}
	saved, err := providerconfig.Save(t.Context(), cfg.ProviderSettingsRoot, "", settings)
	if err != nil {
		t.Fatal(err)
	}
	e = bind()
	pin := preview(c).Criteria.InputsSHA256
	if err := RecheckTaskCriteria(t.Context(), e, cfg, m, c, pin); err != nil {
		t.Fatal(err)
	}
	settings.Repositories[0].Selection = "second"
	if _, err := providerconfig.Save(t.Context(), cfg.ProviderSettingsRoot, saved.Revision, settings); err != nil {
		t.Fatal(err)
	}
	if preview(c).Criteria.InputsSHA256 == pin || RecheckTaskCriteria(t.Context(), e, cfg, m, c, pin) == nil {
		t.Fatal("accepted changed provider selection")
	}
	if files, err := os.ReadDir(cfg.PlansRoot); err != nil || len(files) != 0 {
		t.Fatal("unexpected plan")
	}
}

// The same task used by the independent observer must pass the normal
// pre-run checklist and submission recheck without relaxing either one.
func checkRepairTrialCriteria(t *testing.T, cfg ClampDeliveryConfig) {
	t.Helper()
	task, check, err := contracts.RepairTrialInputs()
	if err != nil {
		t.Fatal(err)
	}
	source, m, _ := clampTestTaskAt(t, task.File)
	source.Delivery = nil
	source.TaskQueue = contracts.ExpectedTaskQueue(source.EvidenceRoot)
	cfg.SourceEnrollment, cfg.Task, cfg.Verifier.PythonCheck = source, &task, &check
	e, err := BindClampDelivery(source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	m.SourceURI = "https://github.com/example/project/issues/1"
	criteria := TaskCriteria{SchemaVersion: contracts.Version, Scope: e.Scope, TaskID: m.TaskID, SourceURI: m.SourceURI,
		BaseRevision: e.BaseRevision, File: task.File, Route: "synthetic-public-file-responses", CheckSHA256: task.CheckSHA256,
		Behavior:   "Clamp integer percentages to the inclusive range 0 to 100.",
		Boundaries: []BoundaryCriterion{{Rule: "Preserve every in-range integer.", Case: 3}, {Rule: "Preserve every in-range integer.", Case: 6}}}
	preview, err := InspectTaskCriteria(t.Context(), e, cfg, m, criteria)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Criteria == nil || len(preview.Criteria.Gaps) != 0 || !contracts.IsDigest(preview.Criteria.InputsSHA256) {
		t.Fatalf("repair checklist cannot reach reviewed submission: %+v", preview.Criteria)
	}
	pin := preview.Criteria.InputsSHA256
	if err := RecheckTaskCriteria(t.Context(), e, cfg, m, criteria, pin); err != nil {
		t.Fatal(err)
	}
	previous := task
	previous.Instructions = strings.ReplaceAll(task.Instructions, "\n", " ")
	old := cfg
	old.Task = &previous
	if err := RecheckTaskCriteria(t.Context(), e, old, m, criteria, pin); err == nil {
		t.Fatal("one-line task reused a different enrollment")
	}
	criteria.Boundaries[0].Rule = criteria.Behavior
	held, err := InspectTaskCriteria(t.Context(), e, cfg, m, criteria)
	if err != nil || held.Criteria == nil || held.Criteria.InputsSHA256 != "" ||
		!reflect.DeepEqual(held.Criteria.Gaps, []string{"boundary_rule_or_case"}) {
		t.Fatalf("repeated behavior did not hold the checklist: %+v, %v", held.Criteria, err)
	}
}
