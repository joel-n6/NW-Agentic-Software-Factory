package candidate

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// PreparePublicFileTask measures a tracked base file and binds the independent
// verification criteria. The result carries no check details or launch grant.
func PreparePublicFileTask(ctx context.Context, enrollment contracts.Enrollment, instructions string, check contracts.PythonCLICheck) (contracts.PublicFileTask, error) {
	if err := enrollment.Validate(enrollment.IssuedAt); err != nil {
		return contracts.PublicFileTask{}, err
	}
	if enrollment.Worker != nil || enrollment.Delivery != nil {
		return contracts.PublicFileTask{}, contracts.Reject(contracts.CodeInvalid, "public task preparation requires an ordinary source enrollment")
	}
	checkDigest, err := check.Digest()
	if err != nil {
		return contracts.PublicFileTask{}, err
	}
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	source, err := sourceRepo(ctx, enrollment.RepositoryPath, enrollment.BaseRevision)
	if err != nil {
		return contracts.PublicFileTask{}, err
	}
	preimage, err := readRegularProposalBlob(ctx, source.path, enrollment.BaseRevision, check.File)
	if err != nil {
		return contracts.PublicFileTask{}, err
	}
	task := contracts.PublicFileTask{
		SchemaVersion:  contracts.Version,
		File:           check.File,
		Instructions:   instructions,
		PreimageSHA256: contracts.SHA256(preimage),
		CheckSHA256:    checkDigest,
	}
	if err := (contracts.PublicTaskInput{Task: task, Preimage: string(preimage)}).Validate(); err != nil {
		return contracts.PublicFileTask{}, err
	}
	return task, nil
}
