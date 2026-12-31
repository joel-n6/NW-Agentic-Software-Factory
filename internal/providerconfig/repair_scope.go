package providerconfig

import (
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// TrialRepairScope is part of the editor-signed policy. Pin the submission
// inputs before enrollment: the resulting settings revision is itself in the
// delivery configuration, so signing its digest here would be circular.
type TrialRepairScope struct {
	EpochID          string                `json:"epoch_id"`
	IssuedAt         time.Time             `json:"issued_at"`
	ExpiresAt        time.Time             `json:"expires_at"`
	File             string                `json:"file"`
	TaskSHA256       string                `json:"task_sha256"`
	ManifestSHA256   string                `json:"manifest_sha256"`
	CorrectionSHA256 string                `json:"correction_sha256"`
	Check            contracts.ReviewCheck `json:"check"`
}

func (p TrialRepairScope) valid() bool {
	return contracts.ValidateEpoch(p.EpochID, p.IssuedAt, p.ExpiresAt, p.IssuedAt) == nil &&
		contracts.PythonCheckPath(p.File) && strings.HasPrefix(p.File, "docs/trials/") &&
		contracts.IsDigest(p.TaskSHA256) && contracts.IsDigest(p.ManifestSHA256) && contracts.IsDigest(p.CorrectionSHA256) &&
		github.RequiredTrialCI(p.Check)
}

func (p *TrialRepairScope) matches(e contracts.Enrollment) bool {
	if p == nil || e.Delivery == nil {
		return false
	}
	d := e.Delivery
	g := d.RepairGrant
	return *p == (TrialRepairScope{EpochID: e.EpochID, IssuedAt: e.IssuedAt, ExpiresAt: e.ExpiresAt,
		File: d.File, TaskSHA256: d.TaskSHA256, ManifestSHA256: g.ManifestSHA256, CorrectionSHA256: g.CorrectionSHA256, Check: g.Check})
}
