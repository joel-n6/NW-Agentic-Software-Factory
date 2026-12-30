//go:build !darwin && !linux

package github

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func gitPushAvailable() error {
	return contracts.Reject(contracts.CodeInvalid, "native Git branch publication requires the macOS or Linux process supervisor")
}

func pushGitCandidate(context.Context, string, Target, string, string) GitPushObservation {
	return GitPushObservation{State: "not_attempted", Reason: "native_git_push_unavailable"}
}

func pushGitRepair(context.Context, string, TrialWriteScope, contracts.ReviewPullIdentity, string, string, string) GitPushObservation {
	return GitPushObservation{State: "not_attempted", Reason: "native_git_push_unavailable"}
}

func pushFirstRepair(context.Context, string, TrialWriteScope, string, string, string) GitPushObservation {
	return GitPushObservation{State: "not_attempted", Reason: "native_git_push_unavailable"}
}
