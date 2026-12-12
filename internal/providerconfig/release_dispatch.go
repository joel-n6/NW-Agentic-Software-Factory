package providerconfig

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

type buildReservation struct {
	Plan github.CandidateBuildPlan `json:"plan"`
	At   time.Time                 `json:"reserved_at"`
}

func matchedBuildSelection(plan github.CandidateBuildPlan, receipt *CandidateSelectionReceipt) bool {
	if receipt == nil || receipt.RecordedAt.IsZero() {
		return false
	}
	p := receipt.Selection.Proposal
	digest, err := contracts.Digest(receipt)
	return err == nil && p.Scope == plan.Scope && p.Branch == "main" && p.Repository == plan.Repository &&
		p.Settings == plan.Settings && p.Revision == plan.Revision && p.Window.Cutoff.Equal(plan.Cutoff) && plan.Selection == digest
}

// ReserveCandidateBuild records one attempt per GitHub repository and cutoff.
// The window stays reserved even when GitHub's response is lost.
func ReserveCandidateBuild(ctx context.Context, path string, plan github.CandidateBuildPlan, now func() time.Time) (bool, error) {
	if _, err := plan.Intent(); err != nil {
		return false, ErrInvalid
	}
	root, err := openRoot(path)
	if err != nil {
		return false, err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	settings, err := load(root)
	if err != nil {
		return false, err
	}
	at := now().UTC()
	proposal, _, policy, err := candidateSelectionTarget(root, settings, plan.Scope, plan.Settings, at)
	if err != nil {
		return false, err
	}
	selection, err := readCandidateSelection(root, policy, proposal)
	if err != nil {
		return false, err
	}
	if !matchedBuildSelection(plan, selection) || at.Before(selection.RecordedAt) {
		return false, ErrConflict
	}
	name, err := buildReservationName(plan.Repository.ID, plan.Cutoff)
	if err != nil {
		return false, err
	}
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	raw, err := json.Marshal(buildReservation{Plan: plan, At: at})
	if err != nil {
		return false, err
	}
	return true, writePrivate(ctx, root, name, raw)
}

func buildReservationName(repo uint64, cutoff time.Time) (string, error) {
	key, err := contracts.Digest(struct {
		Repo   uint64    `json:"repository_id,string"`
		Cutoff time.Time `json:"cutoff"`
	}{repo, cutoff.UTC()})
	return "release-build-" + key + ".json", err
}

func readBuildReservation(path string, receipt *CandidateSelectionReceipt) (*buildReservation, error) {
	root, err := openRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	p := receipt.Selection.Proposal
	name, err := buildReservationName(p.Repository.ID, p.Window.Cutoff)
	if err != nil {
		return nil, err
	}
	file, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if !privateFile(file) {
		return nil, ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	var record buildReservation
	if err != nil || jsoninput.DecodeBounded(raw, &record, maxBytes) != nil ||
		!matchedBuildSelection(record.Plan, receipt) || record.At.Before(receipt.RecordedAt) {
		return nil, ErrConflict
	}
	return &record, nil
}
