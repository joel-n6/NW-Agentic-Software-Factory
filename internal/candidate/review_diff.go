package candidate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ReviewDiff renders the verified blobs outside the target checkout. The
// second result reports whether invisible display controls needed escaping.
func ReviewDiff(ctx context.Context, source contracts.OperatorReviewSource) (string, bool, error) {
	file := source.Review.File
	if !contracts.ValidProposalPath(file) || !contracts.ValidProposalText(source.Before) || !contracts.ValidProposalText(source.After) ||
		source.Before == source.After || contracts.SHA256([]byte(source.Before)) != source.BeforeSHA256 ||
		contracts.SHA256([]byte(source.After)) != source.Review.BlobSHA256 {
		return "", false, contracts.Reject(contracts.CodeConflict, "review diff requires both verified file versions")
	}
	dir, err := os.MkdirTemp("", "factory-review-diff-*")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(dir)
	for _, version := range []struct{ prefix, content string }{{"a", source.Before}, {"b", source.After}} {
		path := filepath.Join(dir, version.prefix, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return "", false, err
		}
		if err := os.WriteFile(path, []byte(version.content), 0600); err != nil {
			return "", false, err
		}
	}
	var patch bytes.Buffer
	// Use the same trusted Git as the verified source and handoff reads.
	ctx = context.WithValue(ctx, installedGitKey{}, installedGitOptions{})
	err = runGitConfigured(ctx, dir, nil, &patch, []string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_ATTR_NOSYSTEM=1"},
		"diff", "--no-index", "--no-prefix", "--no-ext-diff", "--no-textconv", "--no-color", "--text", "--", "a/"+file, "b/"+file)
	// With --no-index, Git returns 1 for a successfully rendered difference.
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || patch.Len() == 0 {
		return "", false, contracts.WithCause(contracts.CodeUnknown, "could not render the reviewed change", err)
	}
	diff := patch.String()
	header, rest, _ := strings.Cut(diff, "\n")
	metadata, body, _ := strings.Cut(rest, "\n")
	// Git computed this blob header in the scratch repository format. The
	// retained candidate evidence contains the actual repository identities.
	if strings.HasPrefix(header, "diff --git ") && strings.HasPrefix(metadata, "index ") {
		diff = header + "\n" + body
	}
	display, escaped := escapeReviewDiff(diff)
	return display, escaped, nil
}

func escapeReviewDiff(patch string) (string, bool) {
	if !strings.ContainsFunc(patch, reviewDisplayControl) {
		return patch, false
	}
	var display strings.Builder
	for _, mark := range patch {
		switch {
		case reviewDisplayControl(mark):
			fmt.Fprintf(&display, `\u{%04X}`, mark)
		case mark == '\\':
			// Distinguish real escapes from the candidate's literal text.
			display.WriteString(`\\`)
		default:
			display.WriteRune(mark)
		}
	}
	return display.String(), true
}

func reviewDisplayControl(mark rune) bool {
	return (mark != '\n' && mark != '\t' && unicode.IsControl(mark)) ||
		unicode.In(mark, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}
