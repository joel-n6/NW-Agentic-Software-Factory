//go:build darwin || linux

package github

import (
	"os"
	"syscall"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Stage verifier inputs under the system sticky directory, independent of
// TMPDIR supplied by the caller. Only root may replace this parent.
func privateVerificationDir(prefix string) (string, error) {
	info, err := os.Stat("/tmp")
	if err != nil {
		return "", err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != 0 || !info.IsDir() || info.Mode()&os.ModeSticky == 0 {
		return "", contracts.Reject(contracts.CodeUnknown, "trusted verification staging is unavailable")
	}
	return os.MkdirTemp("/tmp", prefix)
}
