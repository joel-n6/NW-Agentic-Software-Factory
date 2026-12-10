package providerconfig

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

// ScheduledProposal preserves the first observed candidate for a scope and
// cutoff. It is an operator readback and carries no release authority.
type ScheduledProposal struct {
	SchemaVersion int                              `json:"schema_version"`
	Scope         contracts.Scope                  `json:"scope"`
	Settings      string                           `json:"settings_revision"`
	Window        ReleaseWindow                    `json:"window"`
	Repository    contracts.PublicGitHubRepository `json:"repository"`
	Branch        string                           `json:"branch"`
	Revision      string                           `json:"revision"`
	PullID        uint64                           `json:"pull_id,string"`
	PullNumber    uint64                           `json:"pull_number,string"`
	PullHead      string                           `json:"pull_head"`
	MergedAt      time.Time                        `json:"merged_at"`
	ObservedAt    time.Time                        `json:"observed_at"`
}

var gitRevision = regexp.MustCompile(`^[0-9a-f]{1,128}$`)

func (p ScheduledProposal) valid() bool {
	return p.SchemaVersion == contracts.Version && p.Scope.Validate() == nil && contracts.IsDigest(p.Settings) &&
		p.Window.Number > 0 && !p.Window.Cutoff.IsZero() && p.Repository.Validate() == nil &&
		branchChars.MatchString(p.Branch) && gitRevision.MatchString(p.Revision) && gitRevision.MatchString(p.PullHead) &&
		p.PullID != 0 && p.PullNumber != 0 && !p.MergedAt.IsZero() && !p.MergedAt.After(p.Window.Cutoff) &&
		!p.ObservedAt.Before(p.Window.Cutoff)
}

// canonical stores new proposal instants in UTC. Records are compared as
// whole values, and decoding an offset that is neither UTC nor the machine's
// own zone yields a fresh *time.Location on each read, so equal instants
// would otherwise compare unequal. Only new records are converted: a retained
// record keeps its stored encoding, which signed selections cover.
func (p ScheduledProposal) canonical() ScheduledProposal {
	p.Window.Cutoff, p.MergedAt, p.ObservedAt = p.Window.Cutoff.UTC(), p.MergedAt.UTC(), p.ObservedAt.UTC()
	return p
}

func proposalName(scope contracts.Scope, cutoff time.Time) (string, error) {
	if scope.Validate() != nil || cutoff.IsZero() {
		return "", ErrInvalid
	}
	key, err := contracts.Digest(struct {
		Scope  contracts.Scope `json:"scope"`
		Cutoff time.Time       `json:"cutoff"`
	}{scope, cutoff.UTC()})
	return "release-proposal-" + key + ".json", err
}

func ReadProposal(path string, scope contracts.Scope, cutoff time.Time) (*ScheduledProposal, error) {
	root, err := openRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readProposal(root, scope, cutoff)
}

// ReviewTarget resolves the current retained proposal only under its original
// settings revision. Both CLI and console use this exact scope and cutoff.
func ReviewTarget(path string, scope contracts.Scope, expected string, now time.Time) (contracts.MergedReviewTarget, error) {
	root, err := openRoot(path)
	if err != nil {
		return contracts.MergedReviewTarget{}, err
	}
	defer root.Close()
	settings, err := load(root)
	if err != nil {
		return contracts.MergedReviewTarget{}, err
	}
	_, target, err := releaseReviewTarget(root, settings, scope, expected, now)
	return target, err
}

func releaseReviewTarget(root *os.Root, settings Snapshot, scope contracts.Scope, expected string, now time.Time) (
	ScheduledProposal, contracts.MergedReviewTarget, error,
) {
	var proposal ScheduledProposal
	var target contracts.MergedReviewTarget
	if settings.Revision != expected {
		return proposal, target, ErrConflict
	}
	policy, err := settings.ReleasePolicy(scope)
	if err != nil || policy.GitHub == nil || policy.Reviews == nil {
		return proposal, target, ErrDenied
	}
	calendar, err := settings.ReleaseCalendar(scope, now)
	if err != nil {
		return proposal, target, err
	}
	if calendar.Latest == nil {
		return proposal, target, ErrDenied
	}
	record, err := readProposal(root, scope, calendar.Latest.Cutoff)
	if err != nil {
		return proposal, target, err
	}
	if record == nil {
		return proposal, target, ErrDenied
	}
	if record.Settings != expected || record.Window.Number != calendar.Latest.Number ||
		record.Repository != *policy.GitHub || record.Branch != policy.Branch {
		return proposal, target, ErrConflict
	}
	return *record, contracts.MergedReviewTarget{Scope: scope, Repository: record.Repository, Branch: record.Branch,
		Revision: record.Revision, PullID: record.PullID, PullNumber: record.PullNumber,
		HeadSHA: record.PullHead, MergedAt: record.MergedAt.UTC(), Profiles: *policy.Reviews}, nil
}

func readProposal(root *os.Root, scope contracts.Scope, cutoff time.Time) (*ScheduledProposal, error) {
	name, err := proposalName(scope, cutoff)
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
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	var proposal ScheduledProposal
	if err != nil || jsoninput.DecodeBounded(data, &proposal, maxBytes) != nil || !proposal.valid() ||
		proposal.Scope != scope || !proposal.Window.Cutoff.Equal(cutoff) {
		return nil, ErrInvalid
	}
	return &proposal, nil
}

func RecordProposal(ctx context.Context, path string, p ScheduledProposal, now func() time.Time) (ScheduledProposal, bool, error) {
	if !p.valid() {
		return ScheduledProposal{}, false, ErrInvalid
	}
	p = p.canonical()
	root, err := openRoot(path)
	if err != nil {
		return ScheduledProposal{}, false, err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return ScheduledProposal{}, false, err
	}
	defer lock.Close()

	settings, err := load(root)
	if err != nil {
		return ScheduledProposal{}, false, err
	}
	if settings.Revision != p.Settings {
		return ScheduledProposal{}, false, ErrConflict
	}
	clock := now()
	calendar, err := settings.ReleaseCalendar(p.Scope, clock)
	if err != nil {
		return ScheduledProposal{}, false, err
	}
	policy, err := settings.ReleasePolicy(p.Scope)
	if err != nil {
		return ScheduledProposal{}, false, err
	}
	if calendar.Latest == nil || calendar.Latest.Number != p.Window.Number || calendar.Latest.Pilot != p.Window.Pilot ||
		!calendar.Latest.Cutoff.Equal(p.Window.Cutoff) || p.ObservedAt.After(clock) ||
		policy.GitHub == nil || *policy.GitHub != p.Repository || policy.Branch != p.Branch {
		return ScheduledProposal{}, false, ErrConflict
	}
	previous, err := readProposal(root, p.Scope, p.Window.Cutoff)
	if err != nil {
		return ScheduledProposal{}, false, err
	}
	if previous != nil {
		return *previous, false, nil
	}
	name, err := proposalName(p.Scope, p.Window.Cutoff)
	if err != nil {
		return ScheduledProposal{}, false, err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return ScheduledProposal{}, false, err
	}
	if err := writePrivate(ctx, root, name, data); err != nil {
		return ScheduledProposal{}, false, err
	}
	return p, true, nil
}
