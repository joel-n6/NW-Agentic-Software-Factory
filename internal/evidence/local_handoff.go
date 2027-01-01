package evidence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

// The final handoff has its own call and stage timeout. Retain the entire
// pending review so the original service statement can be checked offline.
type serviceHandoffRecord struct {
	SchemaVersion int                            `json:"schema_version"`
	Pending       contracts.DeliveryProgress     `json:"pending"`
	Decision      contracts.LocalHandoffDecision `json:"decision"`
}

// RecordServiceHandoff preserves a single service decision per child before
// submission. A retained proposal is not proof that Temporal accepted it.
func (s Store) RecordServiceHandoff(ctx context.Context, in contracts.FixtureInput, pending contracts.DeliveryProgress, d contracts.LocalHandoffDecision, deadline, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.Root != in.Enrollment.EvidenceRoot {
		return contracts.Reject(contracts.CodeConflict, "service handoff requires the enrolled evidence store")
	}
	if err := d.VerifyPending(in, pending, deadline, now); err != nil {
		return err
	}
	scope, run, err := artifactDirs(in.Enrollment.Scope, in.Enrollment.EpochID, pending.Call.Run)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(serviceHandoffRecord{contracts.Version, pending, d})
	if err != nil {
		return err
	}
	return s.publish(ctx, scope, "service-handoff-"+run, append(raw, '\n'), jsoninput.MaxBytes)
}

// ResumeServiceHandoff compares a fresh workflow snapshot with the durable
// record. Failures never authorize a replacement signature or a new deadline.
func (s Store) ResumeServiceHandoff(ctx context.Context, in contracts.FixtureInput, pending contracts.DeliveryProgress, deadline, now time.Time) (contracts.LocalHandoffDecision, error) {
	var empty contracts.LocalHandoffDecision
	d, err := s.readServiceHandoff(ctx, in, pending.Call.Run, true)
	if err != nil {
		return empty, err
	}
	if err := d.VerifyPending(in, pending, deadline, now); err != nil {
		return empty, err
	}
	return d, nil
}

// VerifyServiceHandoff checks the exact service decision from authenticated
// workflow history. It grants no new authority and does not consult live policy.
func (s Store) VerifyServiceHandoff(ctx context.Context, in contracts.FixtureInput, accepted contracts.LocalHandoffDecision) error {
	d, err := s.readServiceHandoff(ctx, in, accepted.Statement.Run, false)
	if err != nil {
		return err
	}
	if d != accepted {
		return contracts.Reject(contracts.CodeEvidenceLost, "retained service handoff differs from the accepted update")
	}
	return nil
}

func (s Store) readServiceHandoff(ctx context.Context, in contracts.FixtureInput, run contracts.RunRef, durable bool) (contracts.LocalHandoffDecision, error) {
	var empty contracts.LocalHandoffDecision
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if s.Root != in.Enrollment.EvidenceRoot {
		return empty, contracts.Reject(contracts.CodeConflict, "service handoff requires the enrolled evidence store")
	}
	scope, child, err := artifactDirs(in.Enrollment.Scope, in.Enrollment.EpochID, run)
	if err != nil {
		return empty, err
	}
	dir, err := s.openRunDir(scope, "service-handoff-"+child, false)
	if err != nil {
		return empty, contracts.WithCause(contracts.CodeEvidenceLost, "open retained service handoff", err)
	}
	defer dir.Close()
	var record serviceHandoffRecord
	raw, err := readFile(dir, jsoninput.MaxBytes)
	if err != nil || jsoninput.Decode(raw, &record) != nil || record.SchemaVersion != contracts.Version || record.Pending.Call.Run != run {
		return empty, contracts.WithCause(contracts.CodeEvidenceLost, "invalid retained service handoff", err)
	}
	d := record.Decision
	if err := d.VerifyPending(in, record.Pending, d.Statement.Deadline, d.Statement.AuthorizedAt); err != nil {
		return empty, contracts.WithCause(contracts.CodeEvidenceLost, "service handoff does not match the retained review", err)
	}
	if durable {
		if err := syncDir(dir); err != nil {
			return empty, contracts.WithCause(contracts.CodeEvidenceLost, "persist retained service handoff", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	return d, nil
}
