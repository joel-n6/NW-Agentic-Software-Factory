package control

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

var repairCheckRoles = [3]string{"code", "security", "policy"}

// A recovery read must describe the same ready event, accepted CI inventory,
// review comments and service decision. No credential or write callback is
// needed to recover evidence.
type repairCheckSession struct {
	CI       github.DraftCI
	Ready    github.ReadyReceipt
	Reviewer github.AppInstallationTarget
	Evidence string
	Decision string
	Expires  time.Time
}

func (s repairCheckSession) matches(live github.RepairReviewState, now time.Time) bool {
	if live.Pull != s.CI.Pull || live.Ready.Intent != (github.TrialWriteIntent{}) {
		return false
	}
	ready := live.Ready
	ready.Intent = s.Ready.Intent // GitHub doesn't know the local mutation digest.
	return ready == s.Ready && s.Ready.Event != 0 && s.Ready.Intent.Operation == "ready" &&
		s.Ready.Intent.Head == s.CI.Pull.Head && s.Ready.Intent.PullNumber == s.CI.Pull.PullNumber && s.CI.Pull.Validate() == nil &&
		s.CI.Failure == (contracts.DraftRepairFeedback{}) && live.CI == s.CI.ChecksSHA256 && contracts.IsDigest(live.CI) &&
		live.Proof == s.Evidence && contracts.IsDigest(live.Proof) && contracts.IsDigest(s.Decision) &&
		live.References.Valid() && live.References.Repository == s.Ready.Intent.Repository && live.References.Application == s.Reviewer.AppID &&
		s.Reviewer.AppID != s.Ready.Intent.Publisher && now.Before(s.Expires)
}

func (s repairCheckSession) published(i int, result github.ReviewCheckPublication, at, now time.Time) bool {
	check, app := result.Check, result.App
	names := [3]string{"Codex code review", "Codex Security", contracts.SoloCheckName}
	if result.SchemaVersion != contracts.Version || result.Role != repairCheckRoles[i] || result.State != "observed" || result.Reason != "" || check == nil ||
		check.ID == 0 || check.Name != names[i] || check.AppID != s.Reviewer.AppID || check.HeadSHA != s.CI.Pull.Head || check.Status != "completed" || check.Conclusion != "success" || check.CompletedAt == nil ||
		check.CompletedAt.Before(at.Truncate(time.Second)) || check.CompletedAt.After(now) || !check.CompletedAt.Before(s.Expires) || app == nil {
		return false
	}
	p := s.CI.Pull
	repo := s.Ready.Intent.Repository
	a := app.Target
	return app.SchemaVersion == contracts.Version && app.Installation == s.Reviewer && app.Permission == "checks:write" && app.Effect == "review-check" &&
		app.State == "verified" && app.MintStatus == "issued" && app.RevocationStatus == "revoked" && app.ExpiresAt != nil &&
		!app.ObservedAt.Before(at) && !app.ObservedAt.After(now) && app.ObservedAt.Before(s.Expires) && app.ObservedAt.Before(*app.ExpiresAt) &&
		a.Owner == repo.Owner && a.Repository == repo.Name && a.RepositoryID == repo.ID && a.HeadRepositoryID == repo.ID && a.Scope == p.Scope &&
		a.DraftID == p.PullID && a.DraftNumber == p.PullNumber && a.HeadSHA == p.Head && a.BaseSHA == p.Base && a.BaseBranch == github.TrialBase &&
		a.CheckName == check.Name && a.CheckAppID == check.AppID
}

// Reconcile only a contiguous prefix. A dispatch without a verified App
// result is uncertain. Even if the external check exists, never replay it or
// infer token revocation from a public success.
func (j trialJournal) reconcileRepairChecks(ctx context.Context, s repairCheckSession, live github.RepairReviewState, now time.Time, recoverMissing bool) (int, error) {
	if ctx.Err() != nil || j.scope != s.Ready.Intent.TrialWriteScope || !s.matches(live, now) {
		return 0, errRepairJournal
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	read := func(key string, out any) error { return readPrivatePlanAt(key+".json", out, 16384, root) }
	var timing trialReviewTiming
	var decision string
	if read("review-ready", &timing) != nil || timing.Evidence != s.Evidence || timing.At.Before(s.Ready.At) || timing.At.After(now) || read("decision", &decision) != nil || decision != s.Decision {
		return 0, errRepairJournal
	}
	count := 0
	last := timing.At
	for i, role := range repairCheckRoles {
		var intent trialReviewTiming
		var result github.ReviewCheckPublication
		var receipt github.Check
		var digest string
		start := read("dispatch-"+role, &intent)
		sent := read(role+"-publication", &result)
		recorded := read(role+"-receipt", &receipt)
		done := read(role, &digest)
		if errors.Is(start, fs.ErrNotExist) && errors.Is(sent, fs.ErrNotExist) && errors.Is(recorded, fs.ErrNotExist) && errors.Is(done, fs.ErrNotExist) && live.Published[i] == (github.Check{}) {
			continue
		}
		if count != i || start != nil || sent != nil || intent.Evidence != s.Evidence || intent.At.Before(last) || !s.published(i, result, intent.At, now) {
			return 0, errRepairJournal
		}
		expected, err := contracts.Digest(*result.Check)
		actual, hashErr := contracts.Digest(live.Published[i])
		if err != nil || hashErr != nil || expected != actual {
			return 0, errRepairJournal
		}
		if recoverMissing && errors.Is(recorded, fs.ErrNotExist) && errors.Is(done, fs.ErrNotExist) {
			if err := j.record(role+"-receipt", result.Check); err != nil {
				return 0, err
			}
		} else if pin, err := contracts.Digest(receipt); recorded != nil || err != nil || pin != expected {
			return 0, errRepairJournal
		}
		if recoverMissing && errors.Is(done, fs.ErrNotExist) {
			if err := j.record(role, s.Decision); err != nil {
				return 0, err
			}
		} else if done != nil || digest != s.Decision {
			return 0, errRepairJournal
		}
		last = result.App.ObservedAt
		count++
	}
	var gate string
	if err := read("verified", &gate); !errors.Is(err, fs.ErrNotExist) && (err != nil || gate != s.Decision || count != len(repairCheckRoles)) {
		return 0, errRepairJournal
	}
	return count, nil
}

type repairCheckOps struct {
	now     func() time.Time
	guard   func(context.Context) error
	read    func(context.Context) (github.RepairReviewState, error)
	publish func(context.Context, string) (github.ReviewCheckPublication, error)
	gate    func(context.Context, string) error
}

func (j trialJournal) noMergeStarted() error {
	for _, name := range []string{"intent-merge", "merge-dispatch", "merge-reconciled", "merged"} {
		if _, err := os.Lstat(j.path(name)); !errors.Is(err, fs.ErrNotExist) {
			return errRepairJournal
		}
	}
	return nil
}
func (j trialJournal) ensureRepairChecks(ctx context.Context, s repairCheckSession, ops repairCheckOps) error {
	if ops.guard == nil || ops.now == nil || ops.read == nil || ops.publish == nil || ops.gate == nil {
		return errRepairJournal
	}
	ctx, cancel := context.WithDeadline(ctx, s.Expires)
	defer cancel()
	guard := func(ctx context.Context) error {
		if ctx.Err() != nil || !ops.now().Before(s.Expires) {
			return errRepairJournal
		}
		if err := j.noMergeStarted(); err != nil {
			return err
		}
		if err := ops.guard(ctx); err != nil {
			return err
		}
		return ctx.Err()
	}
	for {
		if err := guard(ctx); err != nil {
			return err
		}
		live, err := ops.read(ctx)
		if err != nil {
			return err
		}
		if err := guard(ctx); err != nil {
			return err
		}
		n, err := j.reconcileRepairChecks(ctx, s, live, ops.now().UTC(), true)
		if err != nil {
			return err
		}
		if n == len(repairCheckRoles) {
			break
		}
		role := repairCheckRoles[n]
		at := ops.now().UTC()
		if err := j.record("dispatch-"+role, trialReviewTiming{At: at, Evidence: s.Evidence}); err != nil {
			return err
		}
		if err := guard(ctx); err != nil {
			return err
		}
		result, err := ops.publish(ctx, role)
		if err != nil {
			return err
		}
		if !s.published(n, result, at, ops.now().UTC()) {
			return errRepairJournal
		}
		if err := j.record(role+"-publication", result); err != nil {
			return err
		}
		// Always return to the independent reader before advancing to another role.
	}
	if err := guard(ctx); err != nil {
		return err
	}
	if err := ops.gate(ctx, s.Decision); err != nil {
		return err
	}
	if err := guard(ctx); err != nil {
		return err
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var existing string
	err = readPrivatePlanAt("verified.json", &existing, 8192, root)
	if errors.Is(err, fs.ErrNotExist) {
		return j.record("verified", s.Decision)
	}
	if err != nil || existing != s.Decision {
		return errRepairJournal
	}
	return nil
}
