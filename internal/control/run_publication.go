package control

import (
	"context"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func trialBinding(home string, c trialController) (operator.NoticeBinding, error) {
	ep, err := operator.OpenNoticeEndpoint()
	b := ep.Binding()
	var installed trialController
	if err != nil || !c.RunControls || checkNoticeController(home, b) != nil ||
		jsoninput.LoadPinned(filepath.Join(home, "controller.json"), b.Installation, &installed) != nil || installed != c {
		return operator.NoticeBinding{}, errRunHold
	}
	return b, nil
}

// Only the original controller can wait for a resume. A restarted controller
// must still reject the consumed issue. No timer grants permission to proceed.
func (r runControls) awaitRunning(ctx context.Context) (runStatus, error) {
	for time.Now().Before(r.target.Expires) {
		s, err := r.change(ctx, nil)
		if err != nil || s.Pending != "" || s.State != "running" && s.State != "paused" {
			return runStatus{}, errRunHold
		}
		if s.State == "running" {
			return s, nil
		}
		select {
		case <-ctx.Done():
			return runStatus{}, errRunHold
		case <-time.After(time.Second):
		}
	}
	return runStatus{}, errRunHold
}

// Perform slow reads outside the journal lock. Even a pause followed by
// resume invalidates that observation. Never issue a second write on error.
func (r runControls) perform(ctx context.Context, role string, before func() error, write func() (string, error)) error {
	switch role {
	case "code", "security", "policy", "merge":
	default:
		return errRunHold
	}
	binding, err := contracts.Digest(r.target)
	if err != nil {
		return errRunHold
	}
	effect := contracts.SHA256([]byte(binding + "/" + role))
	for {
		s, err := r.awaitRunning(ctx)
		if err != nil {
			return err
		}
		if err = before(); err != nil {
			return err
		}
		intent := runChange{Binding: binding, Sequence: s.Sequence, Action: "reserve", Effect: effect, Request: contracts.SHA256([]byte(effect + "/intent"))}
		_, err = r.change(ctx, &intent)
		if err == errRefreshRun {
			continue // Only the reads were invalidated. Nothing was reserved.
		}
		if err != nil || ctx.Err() != nil || !time.Now().Before(r.target.Expires) {
			return errRunHold
		}
		break
	}
	receipt, err := write()
	if err != nil {
		return err
	}
	// Preserve a confirmed result even if the deadline passed in flight.
	observed := context.WithoutCancel(ctx)
	action := "observed"
	if role == "merge" {
		action = "merged"
	}
	_, err = r.change(observed, &runChange{Binding: binding, Sequence: -1, Action: action, Effect: effect, Receipt: receipt, Request: contracts.SHA256([]byte(effect + "/result"))})
	return err
}

// Keep the existing publisher, signed service receipts and seven-check gate.
// The controlled path moves the gate after the wait, before reserving merge.
func (s *trialStages) controlPublication(r *runControls, refresh func(context.Context) error) {
	publish, gate, merge := s.publish, s.gate, s.merge
	s.publish = func(ctx context.Context, role string) error {
		return r.perform(ctx, role, func() error { return refresh(ctx) }, func() (string, error) {
			if err := publish(ctx, role); err != nil {
				return "", err
			}
			raw, err := readReleaseFile(r.root, role+"-receipt.json", 0600, jsoninput.MaxBytes)
			if err != nil || len(raw) == 0 {
				return "", errRunHold
			}
			return contracts.SHA256(raw), nil
		})
	}
	verifiedSequence := -1
	s.gate = func(ctx context.Context, digest string) error {
		verifiedSequence = -1
		status, err := r.awaitRunning(ctx)
		if err != nil || digest != r.target.Run {
			return errRunHold
		}
		if err := gate(ctx, digest); err != nil {
			return err
		}
		verifiedSequence = status.Sequence
		return nil
	}
	s.merge = func(ctx context.Context, digest string) (string, error) {
		var revision string
		err := r.perform(ctx, "merge", func() error {
			status, err := r.change(ctx, nil)
			if err != nil || verifiedSequence < 0 || digest != r.target.Run || refresh(ctx) != nil {
				return errRunHold
			}
			if verifiedSequence != status.Sequence {
				return gate(ctx, digest)
			}
			return nil
		}, func() (string, error) {
			var err error
			revision, err = merge(ctx, digest)
			if err != nil {
				return "", err
			}
			if revision == "" {
				return "", errRunHold
			}
			return contracts.SHA256([]byte(revision)), nil
		})
		return revision, err
	}
}
