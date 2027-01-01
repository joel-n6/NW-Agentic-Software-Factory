package control

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/profiles"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

const publicTaskOutputLimit = 32768

type DeliveryPlanPreparation struct {
	Call        contracts.DeliveryCall      `json:"call"`
	Input       launchpolicy.PreparedInputs `json:"input"`
	Request     contracts.LaunchRequest     `json:"request"`
	Facts       policy.Facts                `json:"facts"`
	PlanWritten bool                        `json:"plan_written"`
}

// PrepareDeliveryPlan builds the private plan only from an exact, authenticated
// owner status. A supplied grant is evaluated before making the plan available
// to the already-admitted workflow.
func PrepareDeliveryPlan(ctx context.Context, enrollment contracts.Enrollment, cfg ClampDeliveryConfig, a contracts.Admission,
	input launchpolicy.PreparedInputs, grant *policy.Grant,
) (DeliveryPlanPreparation, error) {
	now := time.Now().UTC()
	if cfg.Task == nil || enrollment.Delivery == nil || a.Delivery == nil || a.Delivery.CancellationRequested ||
		(a.Delivery.State != contracts.DeliveryWaitingPlan && a.Delivery.State != "RUNNING") {
		return DeliveryPlanPreparation{}, contracts.Reject(contracts.CodeConflict, "owner status does not show an active public-file builder")
	}
	call := a.Delivery.Call
	if call.Validate() != nil || call.Stage != contracts.DeliveryBuild ||
		!now.Before(call.Deadline) || call.Scope != enrollment.Scope || a.Scope != call.Scope || a.EpochID != enrollment.EpochID ||
		a.Run != call.Run || a.RequestDigest != call.RequestSHA256 || call.ConfigSHA256 != enrollment.Delivery.ConfigSHA256 ||
		call.BaseRevision != enrollment.BaseRevision || call.TaskSHA256 != enrollment.Delivery.TaskSHA256 || call.File != cfg.Task.File {
		return DeliveryPlanPreparation{}, contracts.Reject(contracts.CodeConflict, "owner status differs from the exact enrolled public-file builder")
	}
	if _, err := cfg.bind(enrollment); err != nil {
		return DeliveryPlanPreparation{}, err
	}
	provider, err := prepareProviderSelection(cfg.ProviderSettingsRoot, call.Scope, cfg.Native)
	if err != nil {
		return DeliveryPlanPreparation{}, err
	}
	if !matchesRepairSelection(call, provider) {
		return DeliveryPlanPreparation{}, contracts.Reject(contracts.CodeConflict, "delegated correction requires its original provider settings")
	}
	if enrollment.Delivery.FundedPublicTask && call.Attempt != 1 {
		return DeliveryPlanPreparation{}, contracts.Reject(contracts.CodeConflict, "funded public task admits only its initial builder")
	}
	for _, path := range []string{input.Config, input.ContextRequest, input.SubjectBundle} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return DeliveryPlanPreparation{}, contracts.Reject(contracts.CodeInvalid, "prepared profile files require absolute paths")
		}
	}
	if err := worker.ValidateRoot(input.ProfileRoot); err != nil {
		return DeliveryPlanPreparation{}, err
	}
	for _, root := range []string{cfg.PlansRoot, cfg.CandidateRoot, cfg.Native.StateRoot, enrollment.EvidenceRoot, enrollment.RepositoryPath, cfg.Native.LimaHome, cfg.Verifier.LimaHome} {
		if err := lima.SeparateStateRoots(input.ProfileRoot, root); err != nil {
			return DeliveryPlanPreparation{}, err
		}
	}
	preimage, err := candidate.ReadEnrolledProposalPreimage(ctx, enrollment, *cfg.Task)
	if err != nil {
		return DeliveryPlanPreparation{}, err
	}
	task := contracts.PublicTaskInput{Task: *cfg.Task, Preimage: string(preimage), Model: cfg.Native.PublicTaskModel,
		FundedPublicTask: enrollment.Delivery.FundedPublicTask}
	if call.Attempt == 2 {
		delivery := ClampDelivery{Enrollment: enrollment, CandidateRoot: cfg.CandidateRoot, Task: cfg.Task,
			Verifier: cfg.Verifier, VerificationTarget: cfg.VerifierTarget}
		repair, err := delivery.repairInput(ctx, call)
		if err != nil {
			return DeliveryPlanPreparation{}, err
		}
		task.Repair = &repair
	}
	binding, err := task.Binding()
	if err != nil {
		return DeliveryPlanPreparation{}, err
	}
	ref := deliveryLaunch(call, "builder")
	name, err := contracts.Digest(ref)
	if err != nil {
		return DeliveryPlanPreparation{}, err
	}
	var template profiles.FileConfig
	if err := jsoninput.Load(input.Config, &template); err != nil {
		return DeliveryPlanPreparation{}, err
	}
	if template.Profile.Model != task.EffectiveModel() {
		return DeliveryPlanPreparation{}, contracts.Reject(contracts.CodeConflict, "profile model differs from the enrolled task model")
	}
	// The native runner opens the same reviewed diagnostic checkout for each
	// task. Only its logical subject and launch identity are rebound.
	if len(template.Context.Repositories) != 1 || len(template.Context.ReadGrants) != 0 ||
		template.Context.Repositories[0].Scope != template.Context.Subject || template.Context.Factory.Scope == call.Scope {
		return DeliveryPlanPreparation{}, contracts.Reject(contracts.CodeConflict, "delivery requires one reviewed synthetic profile subject and no cross-repository grants")
	}
	template.Profile.Launch = ref
	template.Context.Subject = call.Scope
	template.Context.Repositories[0].Scope = call.Scope
	configName := "config-" + name + ".json"
	if err := publishExactJSON(input.ProfileRoot, configName, template); err != nil {
		return DeliveryPlanPreparation{}, err
	}
	input.Config = filepath.Join(input.ProfileRoot, configName)
	bundle, err := profiles.CompileFiles(ctx, input.Config, input.ContextRequest)
	if err != nil {
		return DeliveryPlanPreparation{}, err
	}
	if _, err := profiles.Materialize(input.ProfileRoot, bundle); err != nil {
		if _, verifyErr := profiles.Verify(input.ProfileRoot, bundle); verifyErr != nil {
			return DeliveryPlanPreparation{}, err
		}
	}
	manifest, files, err := profiles.Snapshot(input.ProfileRoot, bundle)
	if err != nil {
		return DeliveryPlanPreparation{}, err
	}
	request := contracts.LaunchRequest{
		SchemaVersion: contracts.Version, Ref: ref, Kind: contracts.KindPublicTaskCodex,
		RunnerID: cfg.NativeTarget.RunnerID, BootID: cfg.NativeTarget.BootID,
		IssuedAt: call.IssuedAt, Deadline: call.Deadline, OutputLimit: publicTaskOutputLimit,
		ProfileSHA256: cfg.Native.NativeProfileSHA256, PolicySHA256: policy.Digest(), PublicTask: &task,
		CredentialBroker: cfg.Native.CredentialBroker, Provider: provider,
		Prepared: &contracts.PreparedProfile{ManifestSHA256: manifest.Digest, SubjectRevision: manifest.SubjectRevision,
			ConfigSHA256: contracts.SHA256([]byte(files["config.toml"]))},
	}
	runner := cfg.Native.Runner()
	if err := runner.ValidateLaunchTransport(request); err != nil {
		return DeliveryPlanPreparation{}, err
	}
	if _, err := input.Open(ctx, request); err != nil {
		return DeliveryPlanPreparation{}, err
	}
	identity, err := runner.Identity(ctx)
	if err != nil {
		return DeliveryPlanPreparation{}, err
	}
	facts, err := launchpolicy.Inspect(request, manifest, identity, time.Now().UTC())
	if err != nil {
		return DeliveryPlanPreparation{}, err
	}
	result := DeliveryPlanPreparation{Call: call, Input: input, Request: request, Facts: facts}
	if grant == nil {
		return result, nil
	}
	if !time.Now().Before(call.Deadline) {
		return DeliveryPlanPreparation{}, contracts.Reject(contracts.CodeConflict, "scheduled public-file builder deadline has elapsed")
	}
	if _, err := launchpolicy.AuthorizeFacts(ctx, *grant, facts); err != nil {
		return DeliveryPlanPreparation{}, err
	}
	baseSHA256 := cfg.Task.PreimageSHA256
	if call.DraftRepair != nil {
		baseSHA256 = call.DraftRepair.OriginalReview.BlobSHA256
	}
	plan := ClampNativePlan{SchemaVersion: contracts.Version, Call: call, PromptSHA256: binding.PromptSHA256,
		BaseSHA256: baseSHA256, Input: input, Request: request, Grant: *grant}
	if err := publishExactJSON(cfg.PlansRoot, name+".json", plan); err != nil {
		return DeliveryPlanPreparation{}, err
	}
	result.PlanWritten = true
	return result, nil
}

// publishExactJSON exposes only a complete, synced file and never replaces a
// different owner decision. A retry also syncs the directory before returning.
func publishExactJSON(path, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	limit := jsoninput.MaxBytes
	if plan, ok := value.(ClampNativePlan); ok && plan.Call.DraftRepair != nil {
		limit = jsoninput.MaxDraftRepairBytes
	}
	if len(data) > limit {
		return contracts.Reject(contracts.CodeInvalid, "delivery input exceeds the private JSON bound")
	}
	root, err := profiles.OpenOutputRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := ".delivery-" + rand.Text()
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := root.Link(tmp, name); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		var existing json.RawMessage
		if err := readPrivatePlan(path, name, &existing, limit); err != nil {
			return err
		}
		if string(existing) != string(data) {
			return contracts.Reject(contracts.CodeConflict, "different delivery input already owns this launch")
		}
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
