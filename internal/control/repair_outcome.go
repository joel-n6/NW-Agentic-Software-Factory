package control

import (
	"context"
	"errors"
	"io/fs"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

var errRepairExhausted = errors.New("corrected draft failed CI after the only permitted repair")

// correctedCI follows advanceRepair. A restart rechecks green evidence but
// never replaces an observed failure. There is no writer or attempt allocator here.
func (j trialJournal) correctedCI(ctx context.Context, p repairPublication, plan repairAdvancePlan, guard func(context.Context) error, observe func(context.Context, contracts.ReviewPullIdentity, string) (github.DraftCI, error)) error {
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return errRepairJournal
	}
	defer root.Close()
	expected := p.Pull
	expected.Head = plan.Successor
	var receipt advanceReceipt
	if expected.Validate() != nil || expected.Head == p.Pull.Head || readPrivatePlanAt("advanced.json", &receipt, 8192, root) != nil || receipt.Pull != expected || !contracts.IsDigest(receipt.Dispatch) {
		return errRepairJournal
	}
	pin, err := contracts.Digest(receipt)
	if err != nil {
		return err
	}
	var saved github.DraftCI
	err = readPrivatePlanAt("corrected-ci.json", &saved, 8192, root)
	missing := errors.Is(err, fs.ErrNotExist)
	if !missing {
		if err != nil || saved.Pull != expected || saved.PublicationSHA256 != pin || !contracts.IsDigest(saved.ChecksSHA256) {
			return errRepairJournal
		}
		if saved.Failure != (contracts.DraftRepairFeedback{}) {
			return errRepairExhausted
		}
	}
	if err := guard(ctx); err != nil {
		return err
	}
	result, err := observe(ctx, expected, pin)
	if err != nil {
		return err
	}
	if err := guard(ctx); err != nil {
		return err
	}
	var current advanceReceipt
	if ctx.Err() != nil || readPrivatePlanAt("advanced.json", &current, 8192, root) != nil || current != receipt || result.Pull != expected || result.PublicationSHA256 != pin || !contracts.IsDigest(result.ChecksSHA256) {
		return errRepairJournal
	}
	if missing {
		if err := j.record("corrected-ci", result); err != nil {
			return err
		}
	} else if saved != result {
		return errRepairJournal
	}
	if result.Failure != (contracts.DraftRepairFeedback{}) {
		return errRepairExhausted
	}
	return nil
}
