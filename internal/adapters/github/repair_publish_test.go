package github

import (
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func checkRepairPushBinding(t *testing.T, e contracts.Enrollment, a DelegatedTarget, pr Target) {
	t.Helper()
	pub := TrialPublisher{Target: a, Installation: AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 37, AccountID: 10, InstallationID: 20}}
	var err error
	pr.EnrollmentSHA256, err = contracts.Digest(e)
	if err != nil {
		t.Fatal(err)
	}
	pr.BaseBranch = TrialBase
	pr.HeadBranch = pub.branch()
	pr.HeadSHA = strings.Repeat("3", len(headSHA))
	pr.CheckName = e.Delivery.RepairGrant.Check.Name
	pr.CheckAppID = e.Delivery.RepairGrant.Check.AppID
	pr.Deadline = e.ExpiresAt
	if !pub.matchesRepairTarget(e, pr, observedTime) {
		t.Fatal("refused matching repair")
	}
	for name, change := range map[string]func(*Target){
		"producer":         func(p *Target) { p.CheckAppID++ },
		"check":            func(p *Target) { p.CheckName = "other" },
		"fork":             func(p *Target) { p.HeadRepositoryID++ },
		"base":             func(p *Target) { p.BaseBranch = "main" },
		"branch":           func(p *Target) { p.HeadBranch = trialBranch(a.Issue + 1) },
		"unchanged":        func(p *Target) { p.HeadSHA = a.Pull.Head },
		"another draft":    func(p *Target) { p.DraftID++ },
		"other pull":       func(p *Target) { p.DraftNumber++ },
		"other enrollment": func(p *Target) { p.EnrollmentSHA256 = contracts.SHA256([]byte("other")) },
	} {
		t.Run("push binding/"+name, func(t *testing.T) {
			changed := pr
			change(&changed)
			if pub.matchesRepairTarget(e, changed, observedTime) {
				t.Fatal("accepted changed push target")
			}
		})
	}
	if pub.matchesRepairTarget(e, pr, e.ExpiresAt) {
		t.Fatal("expired grant")
	}
}
