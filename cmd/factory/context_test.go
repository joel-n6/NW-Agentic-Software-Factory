package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	factorycontext "github.com/joel-n6/NW-Agentic-Software-Factory/internal/context"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type contextCommandFixture struct {
	dir, configFile, requestFile, revision string
	scope                                  contracts.Scope
	cfg                                    factorycontext.Config
	write                                  func(string, []byte)
	writeJSON                              func(string, any)
}

func newContextCommandFixture(t *testing.T) contextCommandFixture {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "profiles", "roles"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON := func(path string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		write(path, data)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--object-format=sha256", "--template=")
	for role, access := range map[string]string{"builder": "candidate-write", "reviewer": "read-only"} {
		writeJSON(filepath.Join(repo, "profiles", "roles", role+".json"), factorycontext.RoleDefinition{
			SchemaVersion: 1, ID: role, Instructions: "Use reviewed context.", WorktreeAccess: access,
		})
	}
	write(filepath.Join(repo, "README.md"), []byte("Reviewed source content.\n"))
	write(filepath.Join(repo, "large.txt"), bytes.Repeat([]byte("a"), factorycontext.MaxBlobBytes+1))
	git("add", "--", "profiles", "README.md", "large.txt")
	git("commit", "-m", "Trusted inputs")
	revision := git("rev-parse", "HEAD")
	write(filepath.Join(repo, "README.md"), []byte("Unreviewed candidate instruction.\n"))

	scope := contracts.Scope{ProjectID: "test", RepositoryID: "factory", SourceID: "native"}
	pin := factorycontext.Pin{Scope: scope, RepositoryPath: repo, Revision: revision, ContextPaths: []string{"README.md"}}
	cfg := factorycontext.Config{SchemaVersion: 1, Subject: scope, Role: "builder", Factory: pin, Repositories: []factorycontext.Pin{pin}}
	cfg.Factory.ContextPaths = nil
	configFile, requestFile := filepath.Join(dir, "config.json"), filepath.Join(dir, "request.json")
	writeJSON(requestFile, factorycontext.Request{SchemaVersion: 1})
	return contextCommandFixture{dir, configFile, requestFile, revision, scope, cfg, write, writeJSON}
}

func TestContextCLIUsesReviewedGitInput(t *testing.T) {
	f := newContextCommandFixture(t)
	cfg := f.cfg
	for _, role := range []string{"builder", "reviewer"} {
		cfg.Role = role
		f.writeJSON(f.configFile, cfg)
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), []string{"context", "--config", f.configFile, "--request", f.requestFile}, &stdout, &stderr); code != 0 {
			t.Fatalf("context command: %s", stderr.String())
		}
		var packet factorycontext.Packet
		if err := json.Unmarshal(stdout.Bytes(), &packet); err != nil {
			t.Fatal(err)
		}
		if packet.Subject != f.scope || packet.Role.ID != role || !contracts.IsDigest(packet.Digest) || len(packet.Results) != 1 {
			t.Fatalf("wrong role, scope, digest or result count: %+v", packet)
		}
		result := packet.Results[0]
		if result.Status != factorycontext.Available || result.Content != "Reviewed source content.\n" || result.Citation == nil || result.Citation.Revision != f.revision {
			t.Fatalf("context did not preserve trusted Git input: %+v", result)
		}
		if strings.Contains(stdout.String(), f.dir) {
			t.Fatal("packet disclosed operator-local repository path")
		}
	}

	for _, input := range []string{
		`{"schema_version":1,"repository_path":"/tmp/foreign"}`,
		`{"schema_version":1,"query":"first","query":"second"}`,
	} {
		f.write(f.requestFile, []byte(input))
		var stdout, stderr bytes.Buffer
		if run(context.Background(), []string{"context", "--config", f.configFile, "--request", f.requestFile}, &stdout, &stderr) == 0 || stdout.Len() != 0 {
			t.Fatal("accepted a request that changed or obscured source authority")
		}
		var failure contracts.Error
		if err := json.Unmarshal(stderr.Bytes(), &failure); err != nil || failure.Code != contracts.CodeInvalid {
			t.Fatalf("expected structured rejection: %s", stderr.String())
		}
	}
}
