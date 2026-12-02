package contracts

import "time"

const (
	ProcessStep        = "worker-fixture"
	ProcessAttempt     = "fixture-1"
	ProcessLaunch      = "launch-1"
	ProcessWindow      = 90 * time.Second
	ProcessOutputLimit = 4096
	ProcessPollLimit   = 48
)

// WorkerTarget is an operator-pinned deterministic worker, including the exact
// private journal. Task manifests carry only their choice to use this route.
type WorkerTarget struct {
	RunnerID       string `json:"runner_id"`
	BootID         string `json:"boot_id"`
	JournalID      string `json:"journal_id"`
	CapacitySHA256 string `json:"capacity_sha256,omitempty"`
}

func (t WorkerTarget) Validate() error {
	if !slug.MatchString(t.RunnerID) || !slug.MatchString(t.BootID) || !IsDigest(t.JournalID) ||
		(t.CapacitySHA256 != "" && !IsDigest(t.CapacitySHA256)) {
		return Reject(CodeInvalid, "worker target requires runner, boot and private journal identity")
	}
	return nil
}

// ExpectedWorkerTaskQueue keeps managed Activity routing scoped even when
// another enrollment or a legacy poller shares the same evidence directory.
func ExpectedWorkerTaskQueue(evidenceRoot string, scope Scope, target WorkerTarget) string {
	digest, _ := Digest(struct {
		EvidenceRoot string       `json:"evidence_root"`
		Scope        Scope        `json:"scope"`
		Target       WorkerTarget `json:"target"`
	}{evidenceRoot, scope, target})
	return "factory-worker-fixture-v1-" + digest
}

type ProcessCall struct {
	Target    WorkerTarget  `json:"target"`
	TaskQueue string        `json:"task_queue"`
	Request   LaunchRequest `json:"request"`
}

type ProcessProgress struct {
	Call                  ProcessCall    `json:"call"`
	State                 string         `json:"state"`
	Receipt               *LaunchReceipt `json:"receipt,omitempty"`
	CancellationRequested bool           `json:"cancellation_requested,omitempty"`
}

type ProcessResult struct {
	Progress ProcessProgress `json:"progress"`
	Artifact *Artifact       `json:"artifact,omitempty"`
}

func (in FixtureInput) ProcessCall(run RunRef, now time.Time) ProcessCall {
	target := *in.Enrollment.Worker
	return ProcessCall{Target: target, TaskQueue: in.Enrollment.PollQueue(in.InstallationID), Request: LaunchRequest{
		SchemaVersion: Version, Kind: KindFixture, RunnerID: target.RunnerID, BootID: target.BootID,
		Ref:      LaunchRef{Scope: in.Manifest.Scope, Run: run, StepID: ProcessStep, AttemptID: ProcessAttempt, LaunchID: ProcessLaunch},
		IssuedAt: now, Deadline: now.Add(ProcessWindow), OutputLimit: ProcessOutputLimit, FixtureSeconds: in.Manifest.DelaySeconds,
	}}
}

func (p ProcessProgress) Validate(in FixtureInput, run RunRef) error {
	if in.Enrollment.Worker == nil || !in.Manifest.ExecuteWorker {
		return Reject(CodeConflict, "task does not use an enrolled worker")
	}
	expected := in.ProcessCall(run, p.Call.Request.IssuedAt)
	if p.Call != expected {
		return Reject(CodeConflict, "process launch differs from its admitted scope, run or worker target")
	}
	switch p.State {
	case "STARTING", "RUNNING", "CANCEL_REQUESTED", "UNKNOWN", "STOPPED", "SUCCEEDED", "FAILED":
	default:
		return Reject(CodeInvalid, "invalid managed fixture state")
	}
	if p.Receipt == nil {
		if p.State == "STARTING" || p.State == "CANCEL_REQUESTED" || p.State == "UNKNOWN" {
			return p.Call.Request.Validate()
		}
		return Reject(CodeUnknown, "managed fixture outcome has no process receipt")
	}
	if err := p.Call.CheckReceipt(*p.Receipt); err != nil {
		return err
	}
	if (p.State == "STOPPED" || p.State == "SUCCEEDED" || p.State == "FAILED") && p.Receipt.LeaseOccupied {
		return Reject(CodeUnknown, "managed fixture outcome has no stop proof")
	}
	if p.State == "RUNNING" && (!p.Receipt.LeaseOccupied || p.Receipt.State != LaunchRunning) {
		return Reject(CodeConflict, "managed fixture has no accepted running receipt")
	}
	if p.State == "STOPPED" && !p.CancellationRequested {
		return Reject(CodeConflict, "managed fixture has no accepted cancellation")
	}
	if p.State == "SUCCEEDED" && (p.Receipt.State != LaunchExited || p.Receipt.Observation.ExitCode == nil ||
		*p.Receipt.Observation.ExitCode != 0) {
		return Reject(CodeConflict, "managed fixture lacks a successful process exit")
	}
	return nil
}

func (p ProcessCall) CheckReceipt(receipt LaunchReceipt) error {
	in, err := p.Request.Invocation()
	if err != nil {
		return err
	}
	r := p.Request
	if receipt.SchemaVersion != Version || receipt.Ref != r.Ref || receipt.RequestDigest != in.RequestDigest ||
		receipt.UnitName != in.UnitName || receipt.RunnerID != r.RunnerID || receipt.BootID != r.BootID ||
		!receipt.Deadline.Equal(r.Deadline) || !canonicalTime(receipt.CheckedAt) || receipt.CheckedAt.Before(r.IssuedAt) {
		return Reject(CodeConflict, "managed process receipt belongs to another launch or generation")
	}
	switch receipt.State {
	case LaunchPending, LaunchRunning, LaunchExited, LaunchStopped, LaunchUnknown, LaunchCancelPending:
	default:
		return Reject(CodeInvalid, "invalid managed process receipt state")
	}
	if receipt.Observation != nil {
		if receipt.Observation.ObservedAt.After(receipt.CheckedAt) {
			return Reject(CodeConflict, "worker observation arrived after its receipt")
		}
		if err := receipt.Observation.Validate(in); err != nil {
			return err
		}
	}
	if !receipt.LeaseOccupied &&
		(receipt.Observation == nil || !receipt.Observation.StopProof.Complete() ||
			(receipt.State != LaunchStopped && receipt.State != LaunchExited)) {
		return Reject(CodeUnknown, "managed process receipt has no accepted stop proof")
	}
	return nil
}
