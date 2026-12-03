package candidate

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReviewDiffUsesExactBlobs(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	source := contracts.OperatorReviewSource{Before: "fixed\nold\n", After: "fixed\nnew"}
	source.BeforeSHA256 = contracts.SHA256([]byte(source.Before))
	source.Review = contracts.DeliveryReviewInput{File: "tests/helper.py", BlobSHA256: contracts.SHA256([]byte(source.After))}
	patch, err := ReviewDiff(context.Background(), source)
	if err != nil || !strings.Contains(patch, "--- a/tests/helper.py\n+++ b/tests/helper.py\n") ||
		!strings.Contains(patch, " fixed\n-old\n+new\n\\ No newline at end of file") || strings.Contains(patch, temp) {
		t.Fatalf("unexpected review diff: %q, %v", patch, err)
	}
	files, err := os.ReadDir(temp)
	if err != nil || len(files) != 0 {
		t.Fatalf("review scratch remained: %v, %v", files, err)
	}
	for name, change := range map[string]func(*contracts.OperatorReviewSource){
		"escaping path": func(s *contracts.OperatorReviewSource) { s.Review.File = "../escape" },
		"wrong before":  func(s *contracts.OperatorReviewSource) { s.Before = "different" },
		"wrong after":   func(s *contracts.OperatorReviewSource) { s.After = "different" },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := source
			change(&invalid)
			if patch, err := ReviewDiff(context.Background(), invalid); err == nil || patch != "" {
				t.Fatal("returned a diff for unverified file versions")
			}
		})
	}
}
