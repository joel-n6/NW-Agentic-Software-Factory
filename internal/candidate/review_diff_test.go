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
	source := contracts.OperatorReviewSource{Before: "index context\nindex old\n", After: "index context\nindex new"}
	source.BeforeSHA256 = contracts.SHA256([]byte(source.Before))
	source.Review = contracts.DeliveryReviewInput{File: "tests/helper.py", BlobSHA256: contracts.SHA256([]byte(source.After))}
	patch, escaped, err := ReviewDiff(context.Background(), source)
	if err != nil || escaped || !strings.Contains(patch, "--- a/tests/helper.py\n+++ b/tests/helper.py\n") ||
		!strings.Contains(patch, " index context\n-index old\n+index new\n\\ No newline at end of file") ||
		strings.Contains(patch, "\nindex ") || strings.Contains(patch, temp) {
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
			if patch, escaped, err := ReviewDiff(context.Background(), invalid); err == nil || patch != "" || escaped {
				t.Fatal("returned a diff for unverified file versions")
			}
		})
	}
}

func TestReviewDiffEscapesInvisibleUnicodeControls(t *testing.T) {
	for _, tc := range []struct {
		mark rune
		want string
	}{{'\u202e', `\u{202E}`}, {'\u2069', `\u{2069}`}, {'\u2028', `\u{2028}`}, {'\u0085', `\u{0085}`},
		{'\u034f', `\u{034F}`}, {'\ufe0f', `\u{FE0F}`}} {
		input := string(tc.mark) + tc.want + "\t café\n"
		got, escaped := escapeReviewDiff(input)
		if !escaped || got != tc.want+`\`+tc.want+"\t café\n" || strings.ContainsRune(got, tc.mark) {
			t.Fatalf("ambiguous display for U+%04X: %q", tc.mark, got)
		}
	}
	for _, plain := range []string{"café\t雪\n", `\u{202E}`, `path\name`} {
		if got, escaped := escapeReviewDiff(plain); got != plain || escaped {
			t.Fatalf("changed ordinary diff text: %q", got)
		}
	}
	source := contracts.OperatorReviewSource{Before: string('\u202e') + "\n", After: string('\u2069') + "\n"}
	source.BeforeSHA256 = contracts.SHA256([]byte(source.Before))
	source.Review = contracts.DeliveryReviewInput{File: "test.py", BlobSHA256: contracts.SHA256([]byte(source.After))}
	patch, escaped, err := ReviewDiff(context.Background(), source)
	if err != nil || !escaped || !strings.Contains(patch, "-\\u{202E}\n+\\u{2069}\n") {
		t.Fatalf("review did not retain both escaped source markers: %q, %v", patch, err)
	}
}
