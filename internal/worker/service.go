// Package worker supervises one fixture launch per scoped workflow step using
// a private durable host journal. It grants no capability to execute commands.
package worker

import (
	"context"
	"errors"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const operationTimeout = 30 * time.Second

// A broker launch can request its provider dispatch before the first
// observation sees verified files. BrokerStartLimit bounds how long Start keeps
// observing under the step lock. It must leave the broker, which waits for that
// lock and reserves funds within one deadline, enough time to reserve.
const (
	BrokerStartLimit    = 2 * time.Second
	brokerStartInterval = 100 * time.Millisecond
)

// Runner implements the trusted backend transport. It must validate its live
// boot and invocation independently, enforce the launch deadline and capture
// limit, and return uncertainty when a side effect cannot be reconciled.
type Runner interface {
	Start(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error)
	Observe(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error)
	Stop(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error)
}

type credentialBrokerRevoker interface {
	RevokeCredentialBroker(context.Context, contracts.LaunchRef) error
}

type Service struct {
	Root   string
	Runner Runner
	// Prepare validates fresh operator inputs before reserving the step. It
	// may capture transient inputs for Runner.Start. Reconciliation never calls it.
	Prepare func(context.Context, contracts.LaunchRequest) error
	// CapacitySHA256 requires the exact enrolled policy for every fresh launch.
	// Recovery of an existing launch uses its verified, immutable identity.
	CapacitySHA256 string
	// GuardReservation can serialize a fresh journal reservation with an
	// external gate. It does not run for a previously reserved launch.
	GuardReservation func(context.Context, contracts.LaunchRequest, func() error) error
	// Authorize decides a fresh managed launch after Prepare. Reconciliation
	// uses the durable authorization for the original request.
	Authorize func(context.Context, contracts.LaunchRequest) (*contracts.LaunchAuthorization, error)
	now       func() time.Time
}

func (s Service) clock() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

// Start journals intent before its first backend call. Retries observe the
// original immutable launch. A different attempt cannot claim the same step.
func (s Service) Start(ctx context.Context, request contracts.LaunchRequest) (contracts.LaunchReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	in, err := request.Invocation()
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	if s.Runner == nil {
		return contracts.LaunchReceipt{}, contracts.Reject(contracts.CodeInvalid, "worker runner is required")
	}
	now := s.clock()
	if now.Before(request.IssuedAt) {
		return contracts.LaunchReceipt{}, contracts.Reject(contracts.CodeInvalid, "launch issuance is in the future")
	}
	if s.Prepare != nil || s.Authorize != nil || request.PolicySHA256 != "" || !now.Before(request.Deadline) {
		// The scoped journal, when present, is the launch authority even if
		// local preparation inputs are unavailable or the deadline has passed.
		j, err := openJournal(ctx, s.Root, request.Ref, journalWrite)
		if err == nil {
			defer j.close()
			return s.retry(ctx, j, in)
		}
		var missing *contracts.Error
		if !errors.As(err, &missing) || missing.Code != contracts.CodeMissingLineage {
			return contracts.LaunchReceipt{}, err
		}
		if !now.Before(request.Deadline) {
			return contracts.LaunchReceipt{}, contracts.Reject(contracts.CodeExpired, "launch deadline passed before admission")
		}
		preparing, stop := context.WithDeadline(ctx, request.Deadline)
		if err := s.prepareFresh(preparing, &in); err != nil {
			stop()
			return contracts.LaunchReceipt{}, err
		}
		interrupted := preparing.Err()
		stop()
		now = s.clock()
		if !now.Before(request.Deadline) {
			return contracts.LaunchReceipt{}, contracts.Reject(contracts.CodeExpired, "launch deadline passed during preparation or authorization")
		}
		if interrupted != nil {
			return contracts.LaunchReceipt{}, contracts.WithCause(contracts.CodeUnknown, "launch preparation or authorization was interrupted", interrupted)
		}
	}
	r := contracts.LaunchReceipt{
		SchemaVersion: contracts.Version, Ref: request.Ref, RequestDigest: in.RequestDigest,
		RunnerID: request.RunnerID, BootID: request.BootID, UnitName: in.UnitName,
		State: contracts.LaunchPending, CheckedAt: now, Deadline: request.Deadline, LeaseOccupied: true,
	}
	if in.Authorization != nil {
		authorization := *in.Authorization
		r.Authorization = &authorization
	}
	j, err := s.reserveStart(ctx, in, r)
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	defer j.close()
	if !j.fresh {
		return s.retry(ctx, j, in)
	}
	start, stop := context.WithDeadline(ctx, request.Deadline)
	defer stop()
	if start.Err() != nil || !s.clock().Before(request.Deadline) {
		return s.record(j, in, r, contracts.RunnerObservation{}, true)
	}
	observation, err := s.Runner.Start(start, in)
	r, err = s.record(j, in, r, observation, err != nil)
	if err != nil || !request.CredentialBroker {
		return r, err
	}
	return s.confirmBrokerStart(start, j, in, r)
}

// confirmBrokerStart observes an unconfirmed launch again while Start still
// holds the step lock. The broker waits for that lock before it reads the
// receipt, so it decides on the confirmed state and not on the gap between
// unit start and file verification. It never starts the launch again, and an
// outcome that stays unconfirmed is still recorded as unknown.
func (s Service) confirmBrokerStart(ctx context.Context, j *journal, in contracts.LaunchInvocation, r contracts.LaunchReceipt) (contracts.LaunchReceipt, error) {
	ctx, stop := context.WithTimeout(ctx, BrokerStartLimit)
	defer stop()
	for r.State == contracts.LaunchUnknown {
		select {
		case <-ctx.Done():
			return r, nil
		case <-time.After(brokerStartInterval):
		}
		observation, err := s.Runner.Observe(ctx, in)
		if r, err = s.record(j, in, r, observation, err != nil); err != nil {
			return contracts.LaunchReceipt{}, err
		}
	}
	return r, nil
}

func (s Service) prepareFresh(ctx context.Context, in *contracts.LaunchInvocation) error {
	request := in.Request
	if (s.Authorize != nil) != (request.PolicySHA256 != "") {
		return contracts.Reject(contracts.CodeInvalid, "fresh managed launches require both a policy digest and an authorizer")
	}
	if s.Prepare != nil {
		if err := s.Prepare(ctx, request); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return contracts.WithCause(contracts.CodeUnknown, "launch preparation was interrupted", err)
	}
	if s.Authorize == nil {
		return nil
	}
	authorization, err := s.Authorize(ctx, request)
	if err != nil {
		return err
	}
	if authorization == nil {
		return contracts.Reject(contracts.CodeInvalid, "managed launch authorizer returned no allow decision")
	}
	if err := authorization.Validate(in.RequestDigest, request.PolicySHA256); err != nil {
		return err
	}
	decision := *authorization
	in.Authorization = &decision
	return nil
}

func (s Service) retry(ctx context.Context, j *journal, wanted contracts.LaunchInvocation) (contracts.LaunchReceipt, error) {
	in, r, err := j.read(wanted.Request.Ref)
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	if in.RequestDigest != wanted.RequestDigest {
		return contracts.LaunchReceipt{}, contracts.Reject(contracts.CodeConflict, "launch retry has a different request digest")
	}
	return s.observe(ctx, j, in, r)
}

func (s Service) Observe(ctx context.Context, ref contracts.LaunchRef) (contracts.LaunchReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	j, err := s.existing(ctx, ref)
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	defer func() {
		if j != nil {
			j.close()
		}
	}()
	in, r, err := j.read(ref)
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	if needsBrokerRevocation(in, r) {
		if err := s.requestStop(j, &r, true); err != nil {
			return contracts.LaunchReceipt{}, err
		}
		j.close()
		j = nil
		return s.stopBrokerLaunch(ctx, in)
	}
	return s.observe(ctx, j, in, r)
}

// StoredReceipt reads the exact private journal record without changing it or contacting the runner.
func (s Service) StoredReceipt(ctx context.Context, request contracts.LaunchRequest) (contracts.LaunchReceipt, error) {
	return s.storedReceipt(ctx, request, false)
}

// StoredVerificationReceipt permits a historical verifier policy only for
// reading evidence. All other request fields still have to match.
func (s Service) StoredVerificationReceipt(ctx context.Context, request contracts.LaunchRequest) (contracts.LaunchReceipt, error) {
	if request.Verification == nil {
		return contracts.LaunchReceipt{}, contracts.Reject(contracts.CodeInvalid, "historical receipt lookup requires an exact verifier request")
	}
	return s.storedReceipt(ctx, request, true)
}

// StoredVerifierEvidence reads only the exact verifier receipt referenced by
// a recorded review. Missing journal evidence cannot dispatch or recover work.
func (s Service) StoredVerifierEvidence(ctx context.Context, ref contracts.LaunchRef, expected string) (contracts.LaunchReceipt, error) {
	var empty contracts.LaunchReceipt
	if ref.Validate() != nil || !contracts.IsDigest(expected) {
		return empty, contracts.Reject(contracts.CodeInvalid, "historical receipt lookup requires an exact verifier reference")
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	j, err := openJournal(ctx, s.Root, ref, journalRead)
	if err != nil {
		return empty, err
	}
	defer j.close()
	in, record, err := j.read(ref)
	if err != nil {
		return empty, err
	}
	actual, err := contracts.Digest(record)
	if err != nil || actual != expected || in.Request.Verification == nil {
		return empty, contracts.Reject(contracts.CodeConflict, "stored verifier receipt differs from the recorded review")
	}
	return record, nil
}

func (s Service) storedReceipt(ctx context.Context, request contracts.LaunchRequest, historicalPolicy bool) (contracts.LaunchReceipt, error) {
	if err := request.Validate(); err != nil {
		return contracts.LaunchReceipt{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	j, err := openJournal(ctx, s.Root, request.Ref, journalRead)
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	defer j.close()
	in, r, err := j.read(request.Ref)
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	if historicalPolicy {
		request.PolicySHA256 = in.Request.PolicySHA256
	}
	wanted, err := request.Invocation()
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	if in.RequestDigest != wanted.RequestDigest {
		return contracts.LaunchReceipt{}, contracts.Reject(contracts.CodeConflict, "stored receipt belongs to a different request")
	}
	if needsBrokerRevocation(in, r) && !r.LeaseOccupied {
		return contracts.LaunchReceipt{}, brokerRevocationUnavailable()
	}
	return r, nil
}

func (s Service) Stop(ctx context.Context, ref contracts.LaunchRef) (contracts.LaunchReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	j, err := s.existing(ctx, ref)
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	defer func() {
		if j != nil {
			j.close()
		}
	}()
	in, r, err := j.read(ref)
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	if r.State == contracts.LaunchStopped && !r.LeaseOccupied && (!in.Request.CredentialBroker || r.BrokerRevocationConfirmed) {
		return r, nil
	}
	if err := s.requestStop(j, &r, in.Request.CredentialBroker); err != nil {
		return contracts.LaunchReceipt{}, err
	}
	if r.BrokerRevocationPending {
		// Fence the launch locally first, then release the step lock before
		// calling the independent authority. Broker reservation takes that
		// step lock before its own state locks.
		j.close()
		j = nil
		return s.stopBrokerLaunch(ctx, in)
	}
	if !r.LeaseOccupied {
		return r, nil
	}
	observation, err := s.Runner.Stop(ctx, in)
	return s.record(j, in, r, observation, err != nil)
}

func (s Service) requestStop(j *journal, r *contracts.LaunchReceipt, broker bool) error {
	changed := broker && !r.BrokerRevocationPending && !r.BrokerRevocationConfirmed
	if changed {
		r.BrokerRevocationPending = true
	}
	if r.LeaseOccupied && r.CancelRequestedAt == nil {
		now := s.advanceClock(r)
		r.CancelRequestedAt = &now
		r.State = contracts.LaunchCancelPending
		r.Reason = "stop requested; waiting for runner proof"
		changed = true
	}
	if changed {
		return j.save(*r)
	}
	return nil
}

func brokerRevocationUnavailable() error {
	return contracts.Reject(contracts.CodeUnknown, "provider grant revocation is unconfirmed")
}

func needsBrokerRevocation(in contracts.LaunchInvocation, r contracts.LaunchReceipt) bool {
	return in.Request.CredentialBroker && !r.BrokerRevocationConfirmed &&
		(r.BrokerRevocationPending || r.CancelRequestedAt != nil)
}

func (s Service) stopBrokerLaunch(ctx context.Context, expected contracts.LaunchInvocation) (contracts.LaunchReceipt, error) {
	ref := expected.Request.Ref
	revokeErr := errors.New("credential broker cancellation is unavailable")
	if revoker, ok := s.Runner.(credentialBrokerRevoker); ok {
		revokeErr = revoker.RevokeCredentialBroker(ctx, ref)
	}
	j, err := s.existing(ctx, ref)
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	defer j.close()
	in, r, err := j.read(ref)
	if err != nil {
		return contracts.LaunchReceipt{}, err
	}
	if in.RequestDigest != expected.RequestDigest {
		return contracts.LaunchReceipt{}, contracts.Reject(contracts.CodeConflict, "worker invocation changed during broker revocation")
	}
	if r.State == contracts.LaunchStopped && !r.LeaseOccupied && r.BrokerRevocationConfirmed {
		return r, nil
	}
	if !r.LeaseOccupied {
		if !r.BrokerRevocationConfirmed && revokeErr != nil {
			return contracts.LaunchReceipt{}, brokerRevocationUnavailable()
		}
		if r.CancelRequestedAt == nil {
			now := s.advanceClock(&r)
			r.CancelRequestedAt = &now
		}
		r.BrokerRevocationPending = false
		r.BrokerRevocationConfirmed = true
		r.State = contracts.LaunchStopped
		r.Reason = "provider grant revoked; complete runner stop proof verified"
		if err := j.save(r); err != nil {
			return contracts.LaunchReceipt{}, err
		}
		return r, nil
	}
	if err := s.requestStop(j, &r, true); err != nil {
		return contracts.LaunchReceipt{}, err
	}
	if !r.BrokerRevocationConfirmed && revokeErr == nil {
		// Record the independent acknowledgment before attempting guest
		// cleanup. A later stop must not depend on broker availability.
		r.BrokerRevocationPending = false
		r.BrokerRevocationConfirmed = true
		r.Reason = "provider grant revoked; waiting for runner proof"
		if err := j.save(r); err != nil {
			return contracts.LaunchReceipt{}, err
		}
	}
	observation, err := s.Runner.Stop(ctx, in)
	if !r.BrokerRevocationConfirmed {
		// Guest proof cannot close an independently approved spending
		// effect. Retain the lease until a later stop confirms revocation.
		r.Reason = "worker stop requested; provider grant revocation is unconfirmed"
		if err := j.save(r); err != nil {
			return contracts.LaunchReceipt{}, err
		}
		return r, nil
	}
	return s.record(j, in, r, observation, err != nil)
}

func (s Service) existing(ctx context.Context, ref contracts.LaunchRef) (*journal, error) {
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	if s.Runner == nil {
		return nil, contracts.Reject(contracts.CodeInvalid, "worker runner is required")
	}
	return openJournal(ctx, s.Root, ref, journalWrite)
}

func (s Service) observe(ctx context.Context, j *journal, in contracts.LaunchInvocation, r contracts.LaunchReceipt) (contracts.LaunchReceipt, error) {
	pending := needsBrokerRevocation(in, r)
	if pending && !r.LeaseOccupied {
		return contracts.LaunchReceipt{}, brokerRevocationUnavailable()
	}
	if !r.LeaseOccupied || pending {
		return r, nil
	}
	observation, err := s.Runner.Observe(ctx, in)
	return s.record(j, in, r, observation, err != nil)
}

func (s Service) record(j *journal, in contracts.LaunchInvocation, r contracts.LaunchReceipt, o contracts.RunnerObservation, failed bool) (contracts.LaunchReceipt, error) {
	now := s.advanceClock(&r)
	if failed || o.Validate(in) != nil || o.ObservedAt.After(now) || staleObservation(r.Observation, o) {
		r.State = contracts.LaunchUnknown
		r.Reason = "launch or stop outcome is unconfirmed; lease remains occupied"
	} else if o.State == contracts.LaunchUnknown {
		r.State = contracts.LaunchUnknown
		r.Reason = "runner could not confirm current launch state; lease remains occupied"
	} else {
		r.Observation = &o
		r.State = o.State
		r.Reason = ""
		r.LeaseOccupied = !o.StopProof.Complete()
		if r.State == contracts.LaunchExited && r.LeaseOccupied {
			r.Reason = "main process exited; unit and cgroup stop are unconfirmed"
		}
	}
	if r.CancelRequestedAt != nil {
		if r.LeaseOccupied {
			r.State = contracts.LaunchCancelPending
			r.Reason = "stop requested; complete runner proof is still missing"
		} else {
			r.State = contracts.LaunchStopped
			r.Reason = "unit and cgroup absence and start fence verified after stop request"
		}
	}
	if err := j.save(r); err != nil {
		return contracts.LaunchReceipt{}, err
	}
	return r, nil
}

func (s Service) advanceClock(r *contracts.LaunchReceipt) time.Time {
	now := s.clock()
	if now.Before(r.CheckedAt) {
		now = r.CheckedAt
	}
	r.CheckedAt = now
	r.DeadlineElapsed = r.DeadlineElapsed || !now.Before(r.Deadline)
	return now
}

func staleObservation(previous *contracts.RunnerObservation, current contracts.RunnerObservation) bool {
	return previous != nil && (current.ObservedAt.Before(previous.ObservedAt) ||
		(previous.InvocationID != "" && current.State != contracts.LaunchUnknown && current.InvocationID != previous.InvocationID) ||
		(previous.Native != nil && previous.Native.CompanionInvocationID != "" && current.State != contracts.LaunchUnknown &&
			(current.Native == nil || current.Native.CompanionInvocationID != previous.Native.CompanionInvocationID)) ||
		(previous.State == contracts.LaunchExited && current.State == contracts.LaunchRunning))
}
