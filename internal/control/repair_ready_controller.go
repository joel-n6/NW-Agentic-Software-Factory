package control

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// A ready reservation changes the restart boundary. Re-entering the draft
// path after GitHub accepted the write would reject our own ready PR.
func (c *Controller) driveRepairMerge(ctx context.Context, installed trialController, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, correction string, first originalWriter, next correctionWriter, authorize func(context.Context, github.DraftCI) error, perform repairMergeControl) (string, error) {
	if perform == nil || !installed.RunControls || installed.Scope != c.enrollment.Scope || !contracts.IsDigest(installed.ObserverHash) || installed.Publisher != first.signer || authorize == nil || os.Geteuid() == 0 || cfg.ProviderSettingsRoot != reviewHome || first.push == nil || first.draft == nil || next.authorize == nil || first.signer.AppID != next.signer.AppID || first.signer.PublicSHA256 != next.signer.PublicSHA256 {
		return "", errRepairJournal
	}
	plan, err := c.originalWritePlan(ctx, r, m, cfg, reviewHome, correction, first.signer)
	if err != nil {
		return "", err
	}

	j, e := plan.journal, c.enrollment
	started, err := j.readyStarted()
	if err != nil {
		return "", err
	}
	var expected contracts.ReviewPullIdentity
	if !started {
		expected, err = c.driveRepairDraft(ctx, r, m, cfg, correction, first, next, plan)
		if err != nil {
			return "", err
		}
	}
	p, err := j.repairRecords(plan.draft, e, c.now().UTC())
	if err != nil {
		return "", err
	}
	store := evidence.Store{Root: e.EvidenceRoot}
	var child *contracts.Admission
	a, err := c.draftRepairStatus(ctx, r, m, plan.original.Run)
	if err == nil {
		if a.DraftRepair == nil || a.DraftRepair.CheckOriginal(plan.original) != nil || a.DraftRepair.ValidateInput(e, m, plan.original.RequestDigest) != nil {
			return "", errRepairJournal
		}
		if _, err := c.CheckRestore(ctx, r, m, a, cfg.CandidateRoot); err != nil {
			return "", err
		}
		child = &a
	} else if !repairUnreserved(err) {
		return "", err
	}
	ci, err := j.greenDraft(e, p, child, c.now().UTC())
	if err != nil || !started && expected != ci.Pull {
		return "", errRepairJournal
	}
	request := providerconfig.AcceptanceRequest{Revision: installed.Revision, Pull: ci.Pull, Issue: j.scope.Issue, Criteria: j.scope.Criteria}
	guard := func(ctx context.Context) error {
		if err := authorize(ctx, ci); err != nil {
			return err
		}
		if err := m.Validate(e, c.now().UTC()); err != nil {
			return err
		}
		s, err := providerconfig.Load(reviewHome)
		if err != nil {
			return err
		}
		if _, err := s.RepairWritePolicy(e, "ready", c.now()); err != nil {
			return err
		}
		task, err := s.ObserverTask(request, c.now())
		if err != nil || task == "" || task != e.Delivery.TaskSHA256 {
			return errRepairJournal
		}
		if child != nil {
			return store.VerifyDraftRepair(ctx, *child, *child.DraftRepair)
		}
		return store.CheckNoDraftRepair(ctx, plan.original)
	}
	pub := plan.publisher
	pub.Target.Pull = ci.Pull
	marker := plan.draft.marker()
	accept := acceptanceOps{
		guard: func(ctx context.Context) error {
			if err := guard(ctx); err != nil {
				return err
			}
			live, err := j.greenDraft(e, p, child, c.now().UTC())
			if err != nil || live != ci {
				return errRepairJournal
			}
			return nil
		},
		observe: func(ctx context.Context, path string, out *providerconfig.SignedAcceptance) error {
			return trialHelper(ctx, "factory-acceptance", installed.ObserverHash, "evaluate", path, out)
		},
		verify: func(a providerconfig.SignedAcceptance) error {
			s, err := providerconfig.Load(reviewHome)
			if err != nil {
				return err
			}
			_, err = s.CheckAcceptance(a)
			return err
		},
	}
	ready, completed, err := j.readCompletedRequests(e, p, ci, c.now())
	if err != nil {
		return "", err
	}
	if !completed {
		ready, err = j.ensureReady(ctx, e, p, child, ci, readyOperations{now: c.now, guard: guard,
			send: func(ctx context.Context, reserve func(github.TrialWriteIntent) error, verify func(context.Context) error) (github.AppScopeObservation, error) {
				read, closeReader, err := plan.trial.OpenReader(ctx, cfg.RepairGrant.Repository, "", "")
				if err != nil {
					return github.AppScopeObservation{}, err
				}
				writer := pub
				writer.Reserve, writer.Guard = reserve, verify
				app, sendErr := writer.MarkRepairReady(read, e, ci, marker)
				if closeErr := closeReader(); closeErr != nil {
					app.State = "unconfirmed"
					return app, errors.Join(sendErr, closeErr)
				}
				return app, sendErr
			},
			confirm: func(ctx context.Context, res readyReservation) (github.ReadyReceipt, error) {
				read, closeReader, err := plan.trial.OpenReader(ctx, cfg.RepairGrant.Repository, "", "")
				if err != nil {
					return github.ReadyReceipt{}, err
				}
				reader := pub
				reader.JWT, reader.Reserve, reader.Guard = nil, nil, guard
				obs, readErr := reader.ReconcileRepairReady(read, e, ci, marker, p.Pull.Head, res.Intent, res.At)
				if err := errors.Join(readErr, closeReader()); err != nil {
					return github.ReadyReceipt{}, err
				}
				return obs, nil
			},
		})
		if err != nil {
			return "", err
		}

		if err := j.ensureRepairAcceptance(ctx, request, ready, accept); err != nil {
			return "", err
		}
		ready, err = j.requestAcceptedReviews(ctx, e, p, ci, ready, plan, pub, request, accept, c.now)
		if err != nil {
			return "", err
		}
	}
	accept.observe = func(context.Context, string, *providerconfig.SignedAcceptance) error { return errRepairJournal }
	verify := func(ctx context.Context) error {
		saved, ok, err := j.readCompletedRequests(e, p, ci, c.now())
		if err != nil || !ok || saved != ready {
			return errRepairJournal
		}
		return j.ensureRepairAcceptance(ctx, request, ready, accept)
	}
	return j.finishRepair(ctx, installed, e, p, ci, ready, c.now, verify, perform)
}
func (j trialJournal) requestAcceptedReviews(ctx context.Context, e contracts.Enrollment, p repairPublication, ci github.DraftCI, ready github.ReadyReceipt, plan originalWrite, pub github.TrialPublisher, request providerconfig.AcceptanceRequest, accept acceptanceOps, now func() time.Time) (github.ReadyReceipt, error) {
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return github.ReadyReceipt{}, err
	}
	defer root.Close()
	var reservation readyReservation
	if readPrivatePlanAt("intent-ready.json", &reservation, 8192, root) != nil || reservation.CI != ci || reservation.Intent != ready.Intent {
		return github.ReadyReceipt{}, errRepairJournal
	}
	w := github.RepairReviewWindow{CI: ci, Ready: ready, First: p.Pull.Head, Marker: plan.draft.marker(), Reserved: reservation.At}
	// Reading a receipt before a write must never initiate another signature.
	accept.observe = func(context.Context, string, *providerconfig.SignedAcceptance) error { return errRepairJournal }
	guard := func(ctx context.Context) error {
		s, err := providerconfig.Load(reviewHome)
		if err != nil {
			return err
		}
		if _, err := s.RepairWritePolicy(e, "request_reviews", now()); err != nil {
			return err
		}
		return j.ensureRepairAcceptance(ctx, request, ready, accept)
	}
	return j.ensureRepairRequests(ctx, e, p, w, requestOperations{now: now, poll: time.Minute, guard: guard,
		inspect: func(ctx context.Context) (github.RepairRequestStatus, error) {
			read, closeReader, err := plan.trial.OpenReader(ctx, pub.Target.Repository, "", "")
			if err != nil {
				return github.RepairRequestStatus{}, err
			}
			reader := pub
			reader.JWT, reader.Reserve, reader.Guard = nil, nil, guard
			status, err := reader.InspectRepairRequests(read, e, w)
			return status, errors.Join(err, closeReader())
		},
		send: func(ctx context.Context, want github.RepairRequestStatus, reserve func(github.TrialWriteIntent) error, verify func(context.Context) error) (github.AppScopeObservation, error) {
			read, closeReader, err := plan.trial.OpenReader(ctx, pub.Target.Repository, "", "")
			if err != nil {
				return github.AppScopeObservation{}, err
			}
			writer := pub
			writer.Reserve, writer.Guard = reserve, verify
			app, err := writer.SendRepairRequest(read, e, w, want)
			if closeErr := closeReader(); closeErr != nil {
				app.State = "unconfirmed"
				return app, errors.Join(err, closeErr)
			}
			return app, err
		},
	})
}
