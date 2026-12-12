//go:build !darwin && !linux

package github

import (
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func privateVerificationDir(prefix string) (string, error) {
	return "", contracts.Reject(contracts.CodeUnknown, "trusted verification staging is not qualified on this operating system")
}
