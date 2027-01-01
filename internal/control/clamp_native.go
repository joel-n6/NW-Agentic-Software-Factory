package control

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

// ClampNativePlan is an operator-reviewed launch, kept in private host state
// under the digest of the exact builder LaunchRef. It is never loaded from
// candidate files, task messages, model output, or Temporal history.
type ClampNativePlan struct {
	SchemaVersion int                         `json:"schema_version"`
	Call          contracts.DeliveryCall      `json:"call"`
	PromptSHA256  string                      `json:"prompt_sha256"`
	BaseSHA256    string                      `json:"base_sha256"`
	Input         launchpolicy.PreparedInputs `json:"input"`
	Request       contracts.LaunchRequest     `json:"request"`
	Grant         policy.Grant                `json:"grant"`
}

type clampNative struct {
	config           lima.WorkerConfig
	target           contracts.WorkerTarget
	plans            string
	providerSettings string
	task             *contracts.PublicFileTask
	repair           func(context.Context, contracts.DeliveryCall) (contracts.PublicTaskRepair, error)
}

func (n clampNative) Proposal(ctx context.Context, call contracts.DeliveryCall, ref contracts.LaunchRef, action, planSHA256 string) (ClampProposal, error) {
	runner := n.config.Runner()
	service := worker.Service{Root: n.config.StateRoot, Runner: runner, CapacitySHA256: n.target.CapacitySHA256}
	fence := func() (*worker.NoDispatch, error) {
		digest, _ := contracts.Digest(call)
		var closeBroker func(context.Context, contracts.LaunchRef) error
		if n.config.CredentialBroker {
			closeBroker = runner.CloseUndispatchedBrokerGrant
		}
		return fenceNativeBuild(ctx, service, worker.NoDispatch{Ref: ref, CallSHA256: digest, JournalID: n.target.JournalID}, closeBroker)
	}
	if call.Stage == contracts.DeliveryBuild && (action == contracts.DeliveryCancel ||
		action == contracts.DeliveryObserve && !time.Now().Before(call.Deadline)) {
		proof, err := fence()
		if err != nil || proof != nil {
			return ClampProposal{NoDispatch: proof}, err
		}
	}
	plan, err := n.readPlan(ctx, call, ref, action == contracts.DeliveryStart && planSHA256 == "")
	if err != nil {
		return ClampProposal{}, err
	}
	if planSHA256 != "" {
		measured, err := contracts.Digest(plan)
		if err != nil || measured != planSHA256 {
			return ClampProposal{}, contracts.Reject(contracts.CodeConflict, "private plan changed before the approved start")
		}
	}
	request := plan.Request
	service.GuardReservation = n.reservationGuard(call, request.Provider)
	var receipt contracts.LaunchReceipt
	switch action {
	case contracts.DeliveryStart:
		var prepared *launchpolicy.PreparedLaunch
		service.Prepare = func(ctx context.Context, request contracts.LaunchRequest) error {
			if request.PublicTask != nil && request.PublicTask.Repair != nil {
				if n.repair == nil {
					return contracts.Reject(contracts.CodeInvalid, "public task repair requires retained evidence")
				}
				prior, err := n.repair(ctx, plan.Call)
				if err != nil {
					return err
				}
				if prior != *request.PublicTask.Repair {
					return contracts.Reject(contracts.CodeConflict, "repair input differs from the retained prior proposal")
				}
			}
			var err error
			prepared, err = plan.Input.Open(ctx, request)
			if err == nil {
				runner.Prepared = prepared.Payload
			}
			return err
		}
		service.Authorize = func(ctx context.Context, request contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
			identity, err := runner.Identity(ctx)
			if err != nil {
				return nil, err
			}
			return launchpolicy.Authorize(ctx, plan.Grant, request, prepared.Manifest, identity, time.Now().UTC())
		}
		receipt, err = service.Start(ctx, request)
		if service.GuardReservation != nil && errors.Is(err, providerconfig.ErrDenied) {
			proof, fenceErr := fence()
			if fenceErr != nil || proof != nil {
				return ClampProposal{NoDispatch: proof}, fenceErr
			}
			receipt, err = service.Observe(ctx, ref)
		}
	case contracts.DeliveryObserve:
		receipt, err = service.Observe(ctx, ref)
	case contracts.DeliveryCancel:
		receipt, err = service.Stop(ctx, ref)
	default:
		return ClampProposal{}, contracts.Reject(contracts.CodeInvalid, "unsupported native proposal action")
	}
	if err != nil {
		return ClampProposal{}, err
	}
	in, err := request.Invocation()
	if err != nil || receipt.Ref != ref || receipt.RequestDigest != in.RequestDigest {
		return ClampProposal{}, contracts.Reject(contracts.CodeConflict, "native launch differs from the exact approved request")
	}
	out := ClampProposal{Receipt: receipt}
	if receipt.LeaseOccupied {
		return out, nil
	}
	o := receipt.Observation
	if o == nil || o.Validate(in) != nil || !o.StopProof.Complete() || receipt.Authorization == nil ||
		receipt.Authorization.Validate(in.RequestDigest, policy.Digest()) != nil {
		return ClampProposal{}, contracts.Reject(contracts.CodeUnknown, "native builder lacks an authorized terminal observation")
	}
	if receipt.CancelRequestedAt != nil || o.State != contracts.LaunchExited || o.ExitCode == nil || *o.ExitCode != 0 ||
		o.Native == nil || !o.Native.CompanionAbsent || o.Native.ProviderResult == nil {
		return out, nil
	}
	result := o.Native.ProviderResult
	out.Artifact = &candidate.ProposalArtifact{Launch: ref, Text: result.Artifact,
		SHA256: result.ArtifactSHA256, Source: candidate.WorkerProposal}
	return out, nil
}

func fenceNativeBuild(ctx context.Context, service worker.Service, identity worker.NoDispatch, closeBroker func(context.Context, contracts.LaunchRef) error) (*worker.NoDispatch, error) {
	proof, err := service.FenceNoDispatch(ctx, identity)
	if err != nil || proof == nil || closeBroker == nil {
		return proof, err
	}
	if err := closeBroker(ctx, proof.Ref); err != nil {
		return nil, contracts.WithCause(contracts.CodeUnknown, "provider grant closure is unconfirmed", err)
	}
	return proof, nil
}

// CheckPlan reads the exact owner file without preparing a worktree, opening
// the launch journal, or contacting the runner.
func (n clampNative) CheckPlan(ctx context.Context, call contracts.DeliveryCall, ref contracts.LaunchRef) (string, error) {
	plan, err := n.readPlan(ctx, call, ref, false)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	invocation, err := plan.Request.Invocation()
	now := time.Now().UTC()
	if err != nil || plan.Grant.Binding.RequestSHA256 != invocation.RequestDigest ||
		now.Before(plan.Grant.NotBefore) || !now.Before(plan.Grant.ExpiresAt) {
		return "", contracts.Reject(contracts.CodeConflict, "private plan lacks a current grant for its exact request")
	}
	selection := plan.Request.Provider
	if !matchesRepairSelection(call, selection) {
		return "", contracts.Reject(contracts.CodeConflict, "delegated correction requires its original provider settings")
	}
	if selection != nil {
		settings, err := providerconfig.Load(n.providerSettings)
		if err != nil {
			return "", contracts.Reject(contracts.CodeConflict, "provider settings could not be verified")
		}
		if !settings.Allows(ref.Scope, *selection) || delegatedCorrection(call) && settings.Revision != selection.Revision {
			return "", nil
		}
	}
	return contracts.Digest(plan)
}

func (n clampNative) readPlan(ctx context.Context, call contracts.DeliveryCall, ref contracts.LaunchRef, wait bool) (ClampNativePlan, error) {
	if wait {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, call.Deadline)
		defer cancel()
	}
	filename, limit := privatePlanLocation(call, ref)
	var plan ClampNativePlan
	for {
		err := readPrivatePlan(n.plans, filename, &plan, limit)
		if err == nil {
			break
		}
		if !wait || !errors.Is(err, fs.ErrNotExist) {
			return plan, err
		}
		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return plan, ctx.Err()
		case <-timer.C:
		}
	}
	return plan, n.validatePlan(call, ref, plan)
}

func (n clampNative) validatePlan(call contracts.DeliveryCall, ref contracts.LaunchRef, plan ClampNativePlan) error {
	stage := plan.Call
	if plan.SchemaVersion != contracts.Version || stage.Validate() != nil || stage.Stage != contracts.DeliveryBuild ||
		stage.Scope != call.Scope || stage.Run != call.Run || stage.RequestSHA256 != call.RequestSHA256 ||
		stage.ConfigSHA256 != call.ConfigSHA256 || stage.BaseRevision != call.BaseRevision || stage.Attempt != call.Attempt ||
		stage.File != call.File || stage.TaskSHA256 != call.TaskSHA256 {
		return contracts.Reject(contracts.CodeConflict, "native plan differs from enrolled public task and builder")
	}
	expectedStage, _ := contracts.Digest(stage)
	actualStage, _ := contracts.Digest(call)
	if !sameDraftRepair(stage.DraftRepair, call.DraftRepair) ||
		(call.Stage == contracts.DeliveryBuild && expectedStage != actualStage) {
		return contracts.Reject(contracts.CodeConflict, "native plan differs from the scheduled build stage")
	}
	r := plan.Request
	if r.Ref != ref || r.RunnerID != n.target.RunnerID || r.BootID != n.target.BootID ||
		r.CredentialBroker != n.config.CredentialBroker ||
		r.ProfileSHA256 != n.config.NativeProfileSHA256 || r.PolicySHA256 != policy.Digest() || r.Prepared == nil ||
		!r.IssuedAt.Equal(stage.IssuedAt) || !r.Deadline.Equal(stage.Deadline) || r.Validate() != nil {
		return contracts.Reject(contracts.CodeConflict, "native request differs from the scheduled stage and reviewed worker")
	}
	if (n.providerSettings != "") != (r.Provider != nil) || r.Provider != nil && !matchesProviderSelection(r.Provider, n.config) {
		return contracts.Reject(contracts.CodeConflict, "native request differs from its configured provider route")
	}
	prompt, base := contracts.ReviewedClampPrompt, contracts.SHA256([]byte(clampBase))
	if n.task == nil {
		if r.Kind != contracts.KindReviewedCodex || r.PublicTask != nil || stage.TaskSHA256 != "" {
			return contracts.Reject(contracts.CodeConflict, "legacy native request differs from the reviewed clamp")
		}
	} else {
		digest, _ := contracts.Digest(*n.task)
		if r.Kind != contracts.KindPublicTaskCodex || r.PublicTask == nil || r.PublicTask.Task != *n.task || r.PublicTask.Model != n.config.PublicTaskModel ||
			r.PublicTask.FundedPublicTask != n.config.FundedPublicTaskGateway ||
			stage.File != n.task.File || stage.TaskSHA256 != digest {
			return contracts.Reject(contracts.CodeConflict, "native request differs from the enrolled public task")
		}
		repair := r.PublicTask.Repair
		if repair != nil && (repair.CandidateRevision != stage.Candidate || repair.EvidenceSHA256 != stage.Predecessor || repair.Reason != stage.RepairReason) {
			return contracts.Reject(contracts.CodeConflict, "native repair differs from the scheduled candidate and decision")
		}
		prompt, base = r.PublicTask.Prompt(), n.task.PreimageSHA256
		if stage.DraftRepair != nil {
			original := stage.DraftRepair.OriginalReview
			if repair == nil || repair.Correction != stage.DraftRepair.Correction || repair.PriorSHA256 != original.BlobSHA256 {
				return contracts.Reject(contracts.CodeConflict, "native repair differs from the approved draft and correction")
			}
			base = original.BlobSHA256
		}
	}
	if plan.PromptSHA256 != contracts.SHA256([]byte(prompt)) || plan.BaseSHA256 != base {
		return contracts.Reject(contracts.CodeConflict, "native plan differs from the exact task prompt and preimage")
	}
	return nil
}

func privatePlanLocation(call contracts.DeliveryCall, ref contracts.LaunchRef) (string, int) {
	key, _ := contracts.Digest(ref)
	limit := jsoninput.MaxBytes
	if call.DraftRepair != nil {
		limit = jsoninput.MaxDraftRepairBytes
	}
	return key + ".json", limit
}

func readPrivatePlan(root, name string, out any, limit int) error {
	return readPrivatePlanAt(filepath.Join(root, name), out, limit, nil)
}

func readPrivatePlanAt(path string, out any, limit int, root *os.Root) error {
	data, err := readPrivateDeliveryData(path, limit, root)
	if err != nil {
		return err
	}
	if limit == jsoninput.MaxDraftRepairBytes {
		return jsoninput.DecodeDraftRepair(data, out, func() bool { return true })
	}
	return jsoninput.Decode(data, out)
}

var errPrivateDeliveryRead = errors.New("could not read the private delivery input")

// DeliveryInputUnavailable distinguishes a missing or unreadable input from
// one that was read and failed its format or identity checks.
func DeliveryInputUnavailable(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, errPrivateDeliveryRead)
}

func sameDraftRepair(a, b *contracts.DraftRepair) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func readPrivateDeliveryData(path string, limit int, root *os.Root) ([]byte, error) {
	lstat, open := os.Lstat, os.OpenFile
	if root != nil {
		lstat, open = root.Lstat, root.OpenFile
	}
	info, err := lstat(path)
	if err != nil {
		return nil, privateDeliveryReadError(err)
	}
	if !privateDeliveryFile(info) {
		return nil, contracts.Reject(contracts.CodeInvalid, "delivery input requires a private regular owner file")
	}
	file, err := open(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, privateDeliveryReadError(err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return nil, privateDeliveryReadError(err)
	}
	if !privateDeliveryFile(opened) || !os.SameFile(info, opened) {
		return nil, contracts.Reject(contracts.CodeConflict, "private delivery input changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, errPrivateDeliveryRead
	}
	return data, nil
}

func privateDeliveryFile(info os.FileInfo) bool {
	owner, ok := info.Sys().(*syscall.Stat_t)
	return ok && owner.Uid == uint32(os.Geteuid()) && info.Mode().IsRegular() && info.Mode().Perm()&0o077 == 0
}

func privateDeliveryReadError(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fs.ErrNotExist
	case errors.Is(err, fs.ErrPermission):
		return fs.ErrPermission
	case errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) ||
		errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENAMETOOLONG):
		return contracts.Reject(contracts.CodeInvalid, "delivery input requires a private regular owner file")
	default:
		return errPrivateDeliveryRead
	}
}
