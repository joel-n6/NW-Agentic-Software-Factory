package providerconfig

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// TrialRepairScope is part of the editor-signed policy. Pin the submission
// inputs before enrollment: the resulting settings revision is itself in the
// delivery configuration, so signing its digest here would be circular.
type TrialRepairScope struct {
	LocalHandoff     contracts.LocalHandoffOptIn `json:"local_handoff,omitzero"`
	EpochID          string                      `json:"epoch_id"`
	IssuedAt         time.Time                   `json:"issued_at"`
	ExpiresAt        time.Time                   `json:"expires_at"`
	File             string                      `json:"file"`
	TaskSHA256       string                      `json:"task_sha256"`
	ManifestSHA256   string                      `json:"manifest_sha256"`
	CorrectionSHA256 string                      `json:"correction_sha256"`
	Check            contracts.ReviewCheck       `json:"check"`
}

func (p TrialRepairScope) valid() bool {
	return contracts.ValidateEpoch(p.EpochID, p.IssuedAt, p.ExpiresAt, p.IssuedAt) == nil &&
		contracts.PythonCheckPath(p.File) && strings.HasPrefix(p.File, "docs/trials/") &&
		contracts.IsDigest(p.TaskSHA256) && contracts.IsDigest(p.ManifestSHA256) && contracts.IsDigest(p.CorrectionSHA256) &&
		github.RequiredTrialCI(p.Check) && p.LocalHandoff.ValidFor(p.File, p.TaskSHA256)
}

func (p *TrialRepairScope) matches(e contracts.Enrollment) bool {
	if p == nil || e.Delivery == nil {
		return false
	}
	d := e.Delivery
	g := d.RepairGrant
	return *p == (TrialRepairScope{EpochID: e.EpochID, IssuedAt: e.IssuedAt, ExpiresAt: e.ExpiresAt,
		File: d.File, TaskSHA256: d.TaskSHA256, ManifestSHA256: g.ManifestSHA256, CorrectionSHA256: g.CorrectionSHA256, Check: g.Check, LocalHandoff: g.LocalHandoff})
}

// LocalHandoffPolicy returns the maximum delegation for this repair trial.
// A zero result without error keeps the owner path. An error holds the run.
// Even a paired opt-in still requires independent evidence of a reserved
// correction. A second build by itself cannot establish that evidence.
func (s Snapshot) LocalHandoffPolicy(e contracts.Enrollment, now time.Time) (contracts.LocalHandoffOptIn, error) {
	var owner contracts.LocalHandoffOptIn
	if e.Validate(now.UTC()) != nil {
		return owner, ErrDenied
	}
	p, err := s.matchRepairTrial(e)
	if err != nil || p.Delegation.Trial.Base != e.BaseRevision {
		return owner, ErrDenied
	}
	for _, repo := range s.Config.Repositories {
		if repo.Scope == e.Scope {
			switch choice, _ := preference(s.Config.Involvement, repo.Involvement, "handoff"); choice {
			case "automatic":
				return p.Delegation.Trial.Repair.LocalHandoff, nil
			case "ask":
				return owner, nil
			}
			break
		}
	}
	return owner, ErrDenied
}

// GuardLocalHandoff orders a fresh local record against settings replacement.
// The caller verifies the signature and retained workflow and candidate
// evidence before entering. The callback only records local evidence.
func GuardLocalHandoff(ctx context.Context, path string, e contracts.Enrollment, call contracts.DeliveryCall, record func() error) error {
	return guardLocalHandoff(ctx, path, e, call, time.Now, record)
}

func guardLocalHandoff(ctx context.Context, path string, e contracts.Enrollment, call contracts.DeliveryCall, clock func() time.Time, record func() error) error {
	if record == nil {
		return ErrInvalid
	}
	if e.Delivery == nil || call.ServiceHandoff == nil || call.Validate() != nil {
		return ErrDenied
	}
	s := call.ServiceHandoff.Statement
	d := e.Delivery
	pin, err := contracts.Digest(e)
	if err != nil || s.EnrollmentSHA256 != pin || s.Principal != d.RepairGrant.Service.Principal ||
		s.SettingsRevision != d.RepairGrant.SettingsRevision || call.RequestSHA256 != d.RepairGrant.ManifestSHA256 ||
		call.Scope != e.Scope || call.BaseRevision != e.BaseRevision || call.ConfigSHA256 != d.ConfigSHA256 ||
		call.File != d.File || call.TaskSHA256 != d.TaskSHA256 || s.AuthorizedAt.Before(e.IssuedAt) ||
		s.Deadline.After(e.ExpiresAt) || s.Deadline.Sub(s.AuthorizedAt) > contracts.DeliveryWindow {
		return ErrDenied
	}
	return withSettingsLock(ctx, path, func(root *os.Root) error {
		current, err := load(root)
		if err != nil {
			return err
		}
		if current.Revision != s.SettingsRevision {
			return ErrConflict
		}
		now := clock().UTC()
		opt, err := current.LocalHandoffPolicy(e, now)
		if err != nil || opt == (contracts.LocalHandoffOptIn{}) ||
			(call.Attempt == 2 && opt.Mode != contracts.HandoffOriginalAndCorrected) ||
			now.Before(call.IssuedAt) || !now.Before(call.Deadline) {
			return ErrDenied
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return record()
	})
}
