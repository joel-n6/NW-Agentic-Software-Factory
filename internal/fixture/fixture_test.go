package fixture

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPairCollidesOnLocalIdentityButUsesDistinctScopes(t *testing.T) {
	ctx := context.Background()
	priorQueue := ""
	for _, mode := range []string{"shared", "separate"} {
		t.Run(mode, func(t *testing.T) {
			pair, err := Create(ctx, Options{
				Directory:    filepath.Join(t.TempDir(), "fixture"),
				ObjectFormat: "sha256", ProjectMode: mode, Port: DefaultPort,
			})
			if err != nil {
				t.Fatal(err)
			}
			var enrollments [2]contracts.Enrollment
			var manifests [2]contracts.Manifest
			for index, target := range pair.Repositories {
				enrollments[index] = read[contracts.Enrollment](t, target.Enrollment)
				manifests[index] = read[contracts.Manifest](t, target.Manifest)
				if err := manifests[index].Validate(enrollments[index], time.Now()); err != nil {
					t.Fatal(err)
				}
				format, err := git(ctx, target.Repository, "rev-parse", "--show-object-format")
				if err != nil || format != "sha256" {
					t.Fatalf("wrong Git format %q: %v", format, err)
				}
				rev, err := git(ctx, target.Repository, "rev-parse", "--verify", "HEAD^{commit}")
				if err != nil || rev != enrollments[index].BaseRevision {
					t.Fatalf("enrolled revision differs from fixture HEAD: %v", err)
				}
				if _, err := os.Lstat(target.Receipt); !os.IsNotExist(err) {
					t.Fatalf("fixture creation would preempt enrollment receipt: %v", err)
				}
			}
			queue := enrollments[0].TaskQueue
			if queue != enrollments[1].TaskQueue || queue == priorQueue {
				t.Fatal("fixture queues must be shared within a root and distinct across roots")
			}
			priorQueue = queue
			a, b := manifests[0], manifests[1]
			if a.TaskID != b.TaskID || a.SubmissionID != b.SubmissionID || a.BaseRevision != b.BaseRevision {
				t.Fatal("fixture did not reproduce task, submission and revision collisions")
			}
			if sameProject := a.Scope.ProjectID == b.Scope.ProjectID; sameProject != (mode == "shared") {
				t.Fatal("fixture used the wrong project binding")
			}
			if a.Scope.RepositoryID == b.Scope.RepositoryID || a.Scope.SourceID == b.Scope.SourceID || a.WorkflowID() == b.WorkflowID() {
				t.Fatal("fixture did not isolate repository, source and workflow identity")
			}
			if err := a.Validate(enrollments[1], time.Now()); err == nil {
				t.Fatal("cross-repository manifest passed validation")
			}
		})
	}
}

func TestNonemptyDirectoryIsPreserved(t *testing.T) {
	dir := t.TempDir()
	sentinel := filepath.Join(dir, "enrollment-a.json")
	if err := os.WriteFile(sentinel, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Create(context.Background(), Options{Directory: dir, ProjectMode: "shared", Port: DefaultPort})
	if err == nil {
		t.Fatal("fixture replaced an existing directory")
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "existing" {
		t.Fatalf("fixture modified an existing file: %v", err)
	}
}

func read[T any](t *testing.T, path string) T {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var result T
	if err := json.NewDecoder(f).Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}
