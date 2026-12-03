package candidate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ReviewDiff renders the two blobs already verified by the owner socket.
// Generate it outside the target checkout, without reading the working tree.
func ReviewDiff(ctx context.Context, source contracts.OperatorReviewSource) (string, error) {
	file := source.Review.File
	if !contracts.ValidProposalPath(file) || !contracts.ValidProposalText(source.Before) || !contracts.ValidProposalText(source.After) ||
		source.Before == source.After || contracts.SHA256([]byte(source.Before)) != source.BeforeSHA256 ||
		contracts.SHA256([]byte(source.After)) != source.Review.BlobSHA256 {
		return "", contracts.Reject(contracts.CodeConflict, "review diff requires both verified file versions")
	}
	dir, err := os.MkdirTemp("", "factory-review-diff-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	for _, version := range []struct{ prefix, content string }{{"a", source.Before}, {"b", source.After}} {
		path := filepath.Join(dir, version.prefix, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(version.content), 0600); err != nil {
			return "", err
		}
	}
	var patch bytes.Buffer
	err = runGitConfigured(ctx, dir, nil, &patch, []string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_ATTR_NOSYSTEM=1"},
		"diff", "--no-index", "--no-prefix", "--no-ext-diff", "--no-textconv", "--no-color", "--text", "--", "a/"+file, "b/"+file)
	// With --no-index, Git returns 1 for a successfully rendered difference.
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || patch.Len() == 0 {
		return "", contracts.WithCause(contracts.CodeUnknown, "could not render the reviewed change", err)
	}
	return patch.String(), nil
}
