package control

import (
	"context"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

// ClampDeliveryConfig enrolls one reviewed single-file task or the legacy fixture. The
// native plan and exact OPA authorization remain per-launch approvals.
type ClampDeliveryConfig struct {
	RepairGrant          contracts.DraftRepairGrant `json:"repair_grant,omitzero"`
	SchemaVersion        int                        `json:"schema_version"`
	SourceEnrollment     contracts.Enrollment       `json:"source_enrollment"`
	CandidateRoot        string                     `json:"candidate_root"`
	PlansRoot            string                     `json:"plans_root"`
	ProviderSettingsRoot string                     `json:"provider_settings_root,omitempty"`
	Native               lima.WorkerConfig          `json:"native_worker"`
	Verifier             lima.WorkerConfig          `json:"verifier_worker"`
	NativeTarget         contracts.WorkerTarget     `json:"native_target"`
	VerifierTarget       contracts.WorkerTarget     `json:"verifier_target"`
	Task                 *contracts.PublicFileTask  `json:"public_task,omitempty"`
}

func (v ClampDeliveryConfig) bind(e contracts.Enrollment) (contracts.Enrollment, error) {
	if err := v.checkSource(e); err != nil {
		return e, err
	}
	target, err := v.taskTarget()
	if err != nil {
		return e, err
	}
	if v.SchemaVersion != contracts.Version || v.Native.PythonCheck != nil || v.Native.SyntheticGateway ||
		v.Verifier.NativeProfileSHA256 != "" || v.Verifier.SyntheticGateway || v.Verifier.ReviewedGateway || v.Verifier.PublicTaskGateway || v.Verifier.FundedPublicTaskGateway ||
		v.Native.StateRoot != v.Verifier.StateRoot || v.Native.CapacitySHA256 != v.Verifier.CapacitySHA256 ||
		!contracts.IsDigest(v.Native.CapacitySHA256) || v.NativeTarget.Validate() != nil || v.VerifierTarget.Validate() != nil ||
		v.NativeTarget.CapacitySHA256 != v.Native.CapacitySHA256 || v.VerifierTarget.CapacitySHA256 != v.Verifier.CapacitySHA256 ||
		v.NativeTarget.JournalID != v.VerifierTarget.JournalID || v.NativeTarget.RunnerID == v.VerifierTarget.RunnerID {
		return e, contracts.Reject(contracts.CodeConflict, "delivery requires the fixed reviewed builder, keyless verifier, and shared capacity pin")
	}
	for _, c := range []lima.WorkerConfig{v.Native, v.Verifier} {
		if err := c.Validate(); err != nil {
			return e, err
		}
	}
	roots := []string{v.Native.StateRoot, v.CandidateRoot, v.PlansRoot, e.RepositoryPath, e.EvidenceRoot}
	for i, a := range roots {
		if i < 3 {
			if err := worker.ValidateRoot(a); err != nil {
				return e, err
			}
		}
		for _, b := range roots[i+1:] {
			if err := lima.SeparateStateRoots(a, b); err != nil {
				return e, err
			}
		}
	}
	if v.ProviderSettingsRoot != "" {
		if v.Task == nil || !filepath.IsAbs(v.ProviderSettingsRoot) || filepath.Clean(v.ProviderSettingsRoot) != v.ProviderSettingsRoot {
			return e, contracts.Reject(contracts.CodeInvalid, "provider settings require a private absolute directory for a public task")
		}
		for _, root := range append(roots[:len(roots):len(roots)], v.Native.LimaHome, v.Verifier.LimaHome) {
			if err := lima.SeparateStateRoots(v.ProviderSettingsRoot, root); err != nil {
				return e, err
			}
		}
	}
	if err := worker.ValidateCapacitySelection(v.Native.StateRoot, v.Native.CapacitySHA256); err != nil {
		return e, err
	}
	id, err := worker.JournalID(v.Native.StateRoot)
	if err != nil {
		return e, err
	}
	if id != v.NativeTarget.JournalID {
		return e, contracts.Reject(contracts.CodeConflict, "registered delivery journal identity changed")
	}
	digest, err := contracts.Digest(v)
	if err != nil {
		return e, err
	}
	target.ConfigSHA256 = digest
	if e.Delivery != nil && *e.Delivery != target {
		return e, contracts.Reject(contracts.CodeConflict, "reviewed delivery config differs from enrollment")
	}
	if v.Task != nil {
		if err := candidate.VerifyEnrolledProposalPreimage(context.Background(), e, *v.Task); err != nil {
			return e, err
		}
	}
	e.Delivery = &target
	e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, target)
	return e, e.Validate(e.IssuedAt)
}

func (v ClampDeliveryConfig) taskTarget() (contracts.DeliveryTarget, error) {
	if v.Task == nil {
		if v.RepairGrant != (contracts.DraftRepairGrant{}) || !v.Native.ReviewedGateway || v.Native.PublicTaskGateway || v.Native.FundedPublicTaskGateway ||
			v.Native.NativeProfileSHA256 != lima.ReviewedNativeProfileSHA256() || v.Verifier.PythonCheck != nil {
			return contracts.DeliveryTarget{}, contracts.Reject(contracts.CodeConflict, "legacy delivery requires its reviewed clamp builder and verifier")
		}
		return contracts.DeliveryTarget{}, nil
	}
	if err := v.Task.Validate(); err != nil {
		return contracts.DeliveryTarget{}, err
	}
	if v.Native.PublicTaskGateway == v.Native.FundedPublicTaskGateway || v.Native.ReviewedGateway ||
		(v.Native.FundedPublicTaskGateway && v.Native.PublicTaskModel != contracts.PublicTaskLunaModel) ||
		v.Native.NativeProfileSHA256 != v.Native.Runner().ExpectedNativeProfileSHA256() ||
		v.Verifier.PythonCheck == nil || v.Verifier.PythonCheck.File != v.Task.File {
		return contracts.DeliveryTarget{}, contracts.Reject(contracts.CodeConflict, "public task requires its selected isolated builder and file verifier")
	}
	check, err := v.Verifier.PythonCheck.Digest()
	if err != nil || check != v.Task.CheckSHA256 {
		return contracts.DeliveryTarget{}, contracts.WithCause(contracts.CodeConflict, "verifier differs from the task's independently reviewed check", err)
	}
	return v.recordedTaskTarget()
}

// recordedTaskTarget projects the task fields already pinned by enrollment.
func (v ClampDeliveryConfig) recordedTaskTarget() (contracts.DeliveryTarget, error) {
	if v.Task == nil {
		return contracts.DeliveryTarget{}, nil
	}
	digest, err := contracts.Digest(*v.Task)
	return contracts.DeliveryTarget{RepairGrant: v.RepairGrant, File: v.Task.File, TaskSHA256: digest, FundedPublicTask: v.Native.FundedPublicTaskGateway}, err
}

// checkSource compares the unchanged source identity used both at initial
// enrollment and at restart. Only the derived delivery selection is omitted.
func (v ClampDeliveryConfig) checkSource(enrollment contracts.Enrollment) error {
	source := v.SourceEnrollment
	if source.Worker != nil || source.Delivery != nil || source.Validate(source.IssuedAt) != nil {
		return contracts.Reject(contracts.CodeInvalid, "delivery requires a reviewed ordinary source enrollment")
	}
	if err := enrollment.Validate(enrollment.IssuedAt); err != nil {
		return err
	}
	if enrollment.Worker != nil {
		return contracts.Reject(contracts.CodeConflict, "delivery source cannot select a different worker")
	}
	if enrollment.Delivery != nil {
		enrollment.Delivery = nil
		enrollment.TaskQueue = contracts.ExpectedTaskQueue(enrollment.EvidenceRoot)
	}
	want, err := contracts.Digest(source)
	if err != nil {
		return err
	}
	actual, err := contracts.Digest(enrollment)
	if err != nil || want != actual {
		return contracts.Reject(contracts.CodeConflict, "delivery source differs from the reviewed enrollment")
	}
	return nil
}

// BindClampDelivery validates the exact reviewed configuration and produces a
// candidate enrollment. The operator still uses normal factory enrollment.
func BindClampDelivery(e contracts.Enrollment, cfg ClampDeliveryConfig) (contracts.Enrollment, error) {
	if e.Delivery != nil {
		return e, contracts.Reject(contracts.CodeConflict, "delivery binding requires a fresh enrollment")
	}
	return cfg.bind(e)
}

func (c *Controller) ServeClampDelivery(ctx context.Context, cfg ClampDeliveryConfig) error {
	bound, err := cfg.bind(c.enrollment)
	if err != nil {
		return err
	}
	if c.enrollment.Delivery == nil || c.enrollment.TaskQueue != bound.TaskQueue {
		return contracts.Reject(contracts.CodeConflict, "delivery config cannot select an existing queue")
	}
	startup, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	journal, err := worker.JournalID(cfg.Native.StateRoot)
	if err != nil {
		return err
	}
	bindTarget := func(cfg lima.WorkerConfig) (contracts.WorkerTarget, error) {
		identity, err := cfg.Runner().Identity(startup)
		if err != nil {
			return contracts.WorkerTarget{}, err
		}
		return contracts.WorkerTarget{RunnerID: identity.RunnerID, BootID: identity.BootID,
			JournalID: journal, CapacitySHA256: cfg.CapacitySHA256}, nil
	}
	native, err := bindTarget(cfg.Native)
	if err != nil {
		return err
	}
	verify, err := bindTarget(cfg.Verifier)
	if err != nil {
		return err
	}
	cancel()
	if native != cfg.NativeTarget || verify != cfg.VerifierTarget {
		return contracts.Reject(contracts.CodeConflict, "current runner, boot or journal differs from delivery enrollment")
	}
	// Persisted requests still require the exact observed runner and boot.
	// A different boot can report uncertainty but cannot replace a lease.
	delivery := ClampDelivery{
		Enrollment: c.enrollment, CandidateRoot: cfg.CandidateRoot, Task: cfg.Task,
		Verifier: cfg.Verifier, VerificationTarget: verify,
	}
	delivery.Builder = clampNative{config: cfg.Native, target: native, plans: cfg.PlansRoot, providerSettings: cfg.ProviderSettingsRoot, task: cfg.Task, repair: delivery.repairInput}
	return c.serveDelivery(ctx, bound.Delivery.ConfigSHA256, delivery, c.handoffWorker(cfg))
}
