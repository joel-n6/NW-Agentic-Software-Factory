// Package activities bridges Temporal activities to explicit effect adapters.
package activities

import (
	"context"
	"errors"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"go.temporal.io/sdk/temporal"
)

type EvidenceWriter interface {
	Write(context.Context, contracts.EvidenceDocument) (contracts.Artifact, error)
}

type Activities struct {
	Store        EvidenceWriter
	EvidenceRoot string
}

func (a Activities) WriteEvidence(ctx context.Context, input contracts.EvidenceWrite) (contracts.Artifact, error) {
	if a.EvidenceRoot == "" || a.EvidenceRoot != input.EvidenceRoot {
		return contracts.Artifact{}, temporal.NewNonRetryableApplicationError(
			"worker evidence root differs from the admitted evidence root", contracts.CodeConflict, nil,
		)
	}
	artifact, err := a.Store.Write(ctx, input.Document)
	var coded *contracts.Error
	if errors.As(err, &coded) {
		if coded.Code == contracts.CodeInvalid || coded.Code == contracts.CodeConflict {
			return contracts.Artifact{}, temporal.NewNonRetryableApplicationError(coded.Message, coded.Code, nil)
		}
		return contracts.Artifact{}, temporal.NewApplicationError(coded.Message, coded.Code)
	}
	return artifact, err
}
