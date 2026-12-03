package candidate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func TestPreparePublicFileTaskUsesReviewedBaseAndKeepsChecksPrivate(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			ctx := t.Context()
			const file = "tools/convert.py"
			const before = "print(1)\n"
			const driver = "# private driver source\n"
			const expected = "private expected output\n"
			e := publicTaskSource(t, format, map[string]string{file: before})
			check := contracts.PythonCLICheck{
				SchemaVersion: contracts.PythonCLICheckOutputLimitVersion,
				File:          file,
				Driver:        driver,
				Cases:         []contracts.PythonCLICase{{ExpectedStdout: expected}},
			}
			checkDigest, err := check.Digest()
			if err != nil {
				t.Fatal(err)
			}
			checkoutPath := filepath.Join(e.RepositoryPath, file)
			if err := os.WriteFile(checkoutPath, []byte("print(2)\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := gitText(ctx, e.RepositoryPath, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-am", "Advance fixture HEAD"); err != nil {
				t.Fatal(err)
			}
			headBefore, err := gitText(ctx, e.RepositoryPath, "rev-parse", "HEAD")
			if err != nil || headBefore == e.BaseRevision {
				t.Fatalf("expected HEAD to advance beyond the enrolled base: %q, %v", headBefore, err)
			}
			const dirty = "print(3)\n"
			if err := os.WriteFile(checkoutPath, []byte(dirty), 0o644); err != nil {
				t.Fatal(err)
			}
			const instructions = "Adjust the conversion output.\n"
			task, err := PreparePublicFileTask(ctx, e, instructions, check)
			want := contracts.PublicFileTask{
				SchemaVersion: contracts.Version, File: file, Instructions: instructions,
				PreimageSHA256: contracts.SHA256([]byte(before)), CheckSHA256: checkDigest,
			}
			if err != nil || task != want {
				t.Fatalf("task preparation got %+v, %v, want %+v", task, err, want)
			}
			out, err := json.Marshal(task)
			if err != nil || strings.Contains(string(out), "private ") || strings.Contains(string(out), "print(") {
				t.Fatalf("unexpected task JSON %q, %v", out, err)
			}
			if got, err := os.ReadFile(checkoutPath); err != nil || string(got) != dirty {
				t.Fatalf("preparation modified worktree %q, %v", got, err)
			}
			head, err := gitText(ctx, e.RepositoryPath, "rev-parse", "HEAD")
			if err != nil || head != headBefore {
				t.Fatalf("preparation moved HEAD to %q, %v", head, err)
			}
			if err := VerifyEnrolledProposalPreimage(ctx, e, task); err != nil {
				t.Fatal(err)
			}
			task.PreimageSHA256 = contracts.SHA256([]byte(dirty))
			assertCode(t, VerifyEnrolledProposalPreimage(ctx, e, task), contracts.CodeConflict)
		})
	}
}

func TestPreparePublicFileTaskRejectsUnsupportedInputs(t *testing.T) {
	ctx := t.Context()
	const instructions = "Update the conversion.\n"
	e := publicTaskSource(t, "sha256", map[string]string{
		"valid.py":      "print(1)\n",
		"missing-lf.py": "print(1)",
		"binary.py":     "nonprinting byte\x00\n",
		"oversize.py":   strings.Repeat("#", MaxProposalBytes) + "\n",
	})
	for _, test := range []struct {
		name, file, instructions, code string
	}{
		{"untracked", "missing.py", instructions, contracts.CodeConflict},
		{"no final newline", "missing-lf.py", instructions, contracts.CodeConflict},
		{"binary content", "binary.py", instructions, contracts.CodeConflict},
		{"large content", "oversize.py", instructions, contracts.CodeConflict},
		{"invalid path", "../private.py", instructions, contracts.CodeInvalid},
		{"empty instructions", "valid.py", "", contracts.CodeInvalid},
		{"unsupported line separator", "valid.py", "first\u2028second", contracts.CodeConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			check := contracts.PythonCLICheck{
				SchemaVersion: contracts.Version, File: test.file,
				Cases: []contracts.PythonCLICase{{ExpectedStdout: "private expected value"}},
			}
			task, err := PreparePublicFileTask(ctx, e, test.instructions, check)
			assertCode(t, err, test.code)
			if task != (contracts.PublicFileTask{}) || strings.Contains(err.Error(), "private expected value") {
				t.Fatalf("failed preparation exposed input: %+v, %v", task, err)
			}
		})
	}
}

func publicTaskSource(t *testing.T, format string, files map[string]string) contracts.Enrollment {
	t.Helper()
	ctx := t.Context()
	pair, err := fixture.Create(ctx, fixture.Options{Directory: filepath.Join(t.TempDir(), "pair"), ObjectFormat: format, ProjectMode: "shared", Port: fixture.DefaultPort})
	if err != nil {
		t.Fatal(err)
	}
	target := pair.Repositories[0]
	var enrollment contracts.Enrollment
	if err := jsoninput.Load(target.Enrollment, &enrollment); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(target.Repository, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gitText(ctx, target.Repository, "add", "--all"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitText(ctx, target.Repository, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "Seed task source"); err != nil {
		t.Fatal(err)
	}
	enrollment.BaseRevision, err = gitText(ctx, target.Repository, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return enrollment
}
