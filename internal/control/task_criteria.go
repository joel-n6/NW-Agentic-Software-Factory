package control

import (
	"context"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// TaskCriteria is owner input only. It never becomes a manifest or builder prompt.
type TaskCriteria struct {
	SchemaVersion int                 `json:"schema_version"`
	Scope         contracts.Scope     `json:"scope"`
	TaskID        string              `json:"task_id"`
	SourceURI     string              `json:"source_uri,omitempty"`
	BaseRevision  string              `json:"base_revision"`
	File          string              `json:"file"`
	Route         string              `json:"route"`
	CheckSHA256   string              `json:"check_sha256"`
	Behavior      string              `json:"behavior"`
	Boundaries    []BoundaryCriterion `json:"boundaries"`
}

type BoundaryCriterion struct {
	Rule string `json:"rule"`
	Case int    `json:"case"`
}

type CriteriaReport struct {
	InputsSHA256 string   `json:"inputs_sha256,omitempty"`
	SHA256       string   `json:"criteria_sha256"`
	TaskSHA256   string   `json:"task_sha256"`
	Gaps         []string `json:"gaps"`
}

// InspectTaskCriteria compares reviewed public lines and private case numbers.
// Matching those references cannot establish that the tests are sufficient.
func InspectTaskCriteria(ctx context.Context, e contracts.Enrollment, cfg ClampDeliveryConfig, m contracts.Manifest, c TaskCriteria) (DeliveryPreRun, error) {
	if cfg.Task == nil || c.SchemaVersion != contracts.Version {
		return DeliveryPreRun{}, contracts.Reject(contracts.CodeInvalid, "criteria require a versioned checklist and a public-file task")
	}
	out, err := InspectDeliveryPreRun(ctx, e, cfg, m, nil, nil, nil)
	if err != nil {
		return DeliveryPreRun{}, err
	}
	target, err := cfg.taskTarget()
	if err != nil {
		return DeliveryPreRun{}, err
	}
	if err := candidate.VerifyEnrolledProposalPreimage(ctx, e, *cfg.Task); err != nil {
		return DeliveryPreRun{}, err
	}
	digest, err := contracts.Digest(c)
	if err != nil {
		return DeliveryPreRun{}, err
	}
	report := &CriteriaReport{SHA256: digest, TaskSHA256: target.TaskSHA256, Gaps: []string{}}
	gap := func(reason string) { report.Gaps = append(report.Gaps, reason) }
	if c.Scope != out.Scope || c.TaskID != out.TaskID {
		gap("task_identity")
	}
	if c.SourceURI != m.SourceURI {
		gap("source_reference")
	}
	if c.BaseRevision != out.BaseRevision {
		gap("base_revision")
	}
	if c.File != out.AllowedEffects.CandidateFile {
		gap("candidate_file")
	}
	if out.AllowedEffects.CandidateWrite != "private_snapshot_only" || out.AllowedEffects.SourceWrite != "denied" ||
		out.AllowedEffects.TaskSourceWrite != "denied" || out.AllowedEffects.GitHubWrite != "separate_publication_approval" {
		gap("write_scope")
	}
	if c.Route != out.Builder.Route {
		gap("builder_route")
	}
	if c.CheckSHA256 != cfg.Task.CheckSHA256 {
		gap("private_check")
	}
	lines := map[string]bool{}
	for line := range strings.SplitSeq(cfg.Task.Instructions, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines[line] = true
		}
	}
	if !lines[c.Behavior] {
		gap("behavior")
	}
	if len(c.Boundaries) == 0 {
		gap("boundary_rules")
	}
	for _, b := range c.Boundaries {
		if !lines[b.Rule] || b.Rule == c.Behavior || b.Case < 1 || b.Case > len(cfg.Verifier.PythonCheck.Cases) {
			gap("boundary_rule_or_case")
			break
		}
	}
	out.Criteria = report
	if len(report.Gaps) > 0 {
		out.State = "criteria_hold"
		out.NextDecision = "resolve_criteria_before_submission"
		return out, nil
	}
	// The enrollment binds the delivery config, public instructions, route
	// and private check. Pin the complete manifest as well as the checklist.
	provider, err := prepareProviderSelection(cfg.ProviderSettingsRoot, e.Scope, cfg.Native)
	if err != nil {
		return DeliveryPreRun{}, err
	}
	report.InputsSHA256, err = contracts.Digest(struct {
		Enrollment contracts.Enrollment         `json:"enrollment"`
		Manifest   string                       `json:"manifest_sha256"`
		Checklist  string                       `json:"criteria_sha256"`
		Provider   *contracts.ProviderSelection `json:"provider,omitempty"`
	}{e, out.ManifestSHA256, report.SHA256, provider})
	if err != nil {
		return DeliveryPreRun{}, err
	}
	return out, nil
}

// RecheckTaskCriteria validates the same in-memory enrollment and manifest
// passed to Submit. A matching digest grants no authority to launch work.
func RecheckTaskCriteria(ctx context.Context, e contracts.Enrollment, cfg ClampDeliveryConfig, m contracts.Manifest, c TaskCriteria, reviewed string) error {
	out, err := InspectTaskCriteria(ctx, e, cfg, m, c)
	if err != nil {
		return err
	}
	if !contracts.IsDigest(reviewed) || len(out.Criteria.Gaps) != 0 || out.Criteria.InputsSHA256 != reviewed {
		return contracts.Reject(contracts.CodeConflict, "task criteria incomplete or reviewed inputs changed; repeat pre-run")
	}
	return ctx.Err()
}
