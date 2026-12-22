package providerconfig

import (
	"regexp"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ReleasePolicy records integration, preview and signing policy for one repository.
type ReleasePolicy struct {
	SoloHoldPaths       []string                          `json:"solo_hold_paths,omitempty"`
	Delegation          *ReviewDelegation                 `json:"review_delegation,omitempty"`
	Branch              string                            `json:"branch"`
	Strategy            string                            `json:"strategy"`
	Schedule            *PreviewSchedule                  `json:"schedule,omitempty"`
	PilotWindows        int                               `json:"pilot_windows"`
	GitHub              *contracts.PublicGitHubRepository `json:"github,omitempty"`
	Reviews             *contracts.ReviewProfiles         `json:"reviews,omitempty"`
	IndependentReviewer *contracts.GitHubReviewer         `json:"independent_reviewer,omitempty"`
	LocalReviews        *contracts.LocalReviewAuthority   `json:"local_reviews,omitempty"`
	PolicyEditor        *contracts.LocalReviewAuthority   `json:"policy_editor,omitempty"`
	CandidateSelector   *contracts.LocalReviewAuthority   `json:"candidate_selector,omitempty"`
	ReleasePublisher    *contracts.LocalReviewAuthority   `json:"release_publisher,omitempty"`
}

type PreviewSchedule struct {
	EveryWeeks int    `json:"every_weeks"`
	FirstDate  string `json:"first_date"`
	Cutoff     string `json:"cutoff"`
	TimeZone   string `json:"time_zone"`
}

var branchChars = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]{0,127}$`)
var zoneName = regexp.MustCompile(`^(UTC|[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)+)$`)

func validSoloHoldPath(name string) bool {
	if strings.ContainsRune(name, 0xfffd) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func (p ReleasePolicy) valid() bool {
	if p.SoloHoldPaths != nil {
		if p.Reviews == nil || !p.Reviews.Solo || len(p.SoloHoldPaths) == 0 || len(p.SoloHoldPaths) > 64 {
			return false
		}
		seen := map[string]bool{}
		for _, name := range p.SoloHoldPaths {
			if !validSoloHoldPath(name) || len(name) > 240 || strings.ContainsAny(name, "*?[]\\\r\n\t\x00") || strings.TrimSpace(name) != name || seen[name] {
				return false
			}
			seen[name] = true
		}
	}
	if !p.validDelegation() || !branchChars.MatchString(p.Branch) || strings.Contains(p.Branch, "..") || strings.HasSuffix(p.Branch, ".") ||
		p.PilotWindows < 0 || p.PilotWindows > 12 || p.GitHub != nil && p.GitHub.Validate() != nil ||
		p.Reviews != nil && (p.GitHub == nil || p.Reviews.Validate() != nil || p.Reviews.Solo && (p.IndependentReviewer == nil || p.LocalReviews == nil)) ||
		p.IndependentReviewer != nil && (p.GitHub == nil || p.IndependentReviewer.Validate() != nil) ||
		p.LocalReviews != nil && (p.GitHub == nil || p.LocalReviews.Validate() != nil) ||
		p.PolicyEditor != nil && p.PolicyEditor.Validate() != nil ||
		p.CandidateSelector != nil && (p.GitHub == nil || p.Reviews == nil || p.CandidateSelector.Validate() != nil) ||
		p.ReleasePublisher != nil && (p.CandidateSelector == nil || p.ReleasePublisher.Validate() != nil) {
		return false
	}
	for part := range strings.SplitSeq(p.Branch, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	switch p.Strategy {
	case "squash", "merge", "rebase":
		return p.Schedule == nil || p.Schedule.valid()
	default:
		return false
	}
}

func (s Snapshot) ReleasePolicy(scope contracts.Scope) (ReleasePolicy, error) {
	for _, repo := range s.Config.Repositories {
		if repo.Scope == scope && repo.Release != nil {
			return *repo.Release, nil
		}
	}
	return ReleasePolicy{}, ErrDenied
}

func (s PreviewSchedule) valid() bool {
	if s.EveryWeeks < 1 || s.EveryWeeks > 4 || len(s.FirstDate) != len(time.DateOnly) ||
		len(s.Cutoff) != len("15:04") || len(s.TimeZone) > 64 || !zoneName.MatchString(s.TimeZone) ||
		strings.HasPrefix(s.TimeZone, "right/") || strings.HasPrefix(s.TimeZone, "posix/") {
		return false
	}
	date, dateErr := time.Parse(time.DateOnly, s.FirstDate)
	cutoff, cutoffErr := time.Parse("15:04", s.Cutoff)
	if dateErr != nil || date.Year() < 2000 || cutoffErr != nil || cutoff.Format("15:04") != s.Cutoff {
		return false
	}
	_, err := time.LoadLocation(s.TimeZone)
	return err == nil
}
