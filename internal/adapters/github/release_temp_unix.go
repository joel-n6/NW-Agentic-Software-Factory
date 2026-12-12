//go:build darwin || linux

package github

import (
	"errors"
	"os"
	"syscall"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Stage verifier inputs under the system sticky directory, independent of
// TMPDIR supplied by the caller. Only root may replace this parent.
func privateVerificationDir(prefix string) (string, error) {
	return privateVerificationDirIn("/tmp", prefix)
}

func privateVerificationDirIn(parent, prefix string) (string, error) {
	info, err := os.Stat(parent)
	if err != nil {
		return "", contracts.WithCause(contracts.CodeUnknown, "trusted verification staging is unavailable", err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != 0 || !info.IsDir() || info.Mode()&os.ModeSticky == 0 {
		return "", contracts.Reject(contracts.CodeUnknown, "trusted verification staging is unavailable")
	}
	dir, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		return "", contracts.WithCause(contracts.CodeUnknown, "trusted verification staging could not be created", err)
	}
	if err := secureVerificationStaging(dir); err != nil {
		cleanupErr := os.RemoveAll(dir)
		if cleanupErr != nil {
			cleanupErr = errors.Join(errVerificationCleanup, cleanupErr)
		}
		return "", contracts.WithCause(contracts.CodeUnknown, "trusted verification staging ACL or ownership is unsafe; inspect private verification directories before retrying", errors.Join(err, cleanupErr))
	}
	return dir, nil
}
