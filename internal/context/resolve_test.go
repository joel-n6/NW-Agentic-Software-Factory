package context

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRolesAndSkillScopesStayPinnedDuringCandidateChanges(t *testing.T) {
	repo := newRepo(t)
	repo.write(t, "profiles/roles/builder.json", roleJSON(Builder, "candidate-write", "trusted builder"))
	repo.write(t, "profiles/roles/reviewer.json", roleJSON(Reviewer, "read-only", "trusted reviewer"))
	repo.write(t, "skills/factory/shared/SKILL.md", "trusted factory skill")
	factoryRevision := repo.commit(t)
	repo.write(t, ".factory/skills/shared/SKILL.md", "approved project skill")
	repo.write(t, "AGENTS.md", "approved project context")
	projectRevision := repo.commit(t)
	repo.write(t, "profiles/roles/builder.json", roleJSON(Builder, "candidate-write", "candidate directions"))
	repo.write(t, "skills/factory/shared/SKILL.md", "unapproved factory skill")
	repo.write(t, ".factory/skills/shared/SKILL.md", "unapproved project skill")
	repo.write(t, "AGENTS.md", "candidate instructions")
	candidate := repo.commit(t)
	repo.write(t, "AGENTS.md", "uncommitted instructions")
	repo.command(t, "replace", projectRevision, candidate)

	subject := scope("factory")
	cfg := Config{SchemaVersion: Version, Role: Builder, Subject: subject,
		Factory: Pin{Scope: subject, RepositoryPath: string(repo), Revision: factoryRevision, Skills: []string{"shared"}},
		Repositories: []Pin{{Scope: subject, RepositoryPath: string(repo), Revision: projectRevision,
			ContextPaths: []string{"AGENTS.md"}, Skills: []string{"shared"}}},
	}
	// Ambient Git overrides must not affect the selected repository, revision,
	// or pathspec interpretation.
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "not-a-repository"))
	t.Setenv("GIT_LITERAL_PATHSPECS", "0")
	packet := assemble(t, cfg, Request{SchemaVersion: Version})

	if packet.Role.ID != Builder || packet.Role.Instructions != "trusted builder" ||
		packet.Role.WorktreeAccess != "candidate-write" || packet.Role.Citation.Revision != factoryRevision {
		t.Fatalf("builder role escaped factory pin: %+v", packet.Role)
	}
	if len(packet.Skills) != 2 || packet.Skills[0].Scope != "factory" || packet.Skills[1].Scope != "project" ||
		packet.Skills[0].Name != packet.Skills[1].Name ||
		packet.Skills[0].Content != "trusted factory skill" || packet.Skills[1].Content != "approved project skill" ||
		packet.Skills[0].Citation.Revision != factoryRevision || packet.Skills[1].Citation.Revision != projectRevision {
		t.Fatalf("skill scopes or revision pins collapsed: %+v", packet.Skills)
	}
	if len(packet.Results) != 1 || packet.Results[0].Content != "approved project context" ||
		packet.Results[0].Citation.SHA256 != contracts.SHA256([]byte("approved project context")) {
		t.Fatalf("context did not come from the exact project pin: %+v", packet.Results)
	}

	stale := assemble(t, cfg, Request{SchemaVersion: Version, Sources: []Source{
		{Scope: subject, Revision: candidate, Path: "AGENTS.md"},
	}}).Results[0]
	if stale.Status != Stale || stale.Content != "" || stale.Citation != nil {
		t.Fatalf("candidate revision received scoped pinned context: %+v", stale)
	}

	// Moving trusted local paths does not change the portable provenance digest.
	moved := filepath.Join(t.TempDir(), "reused")
	if err := os.Rename(string(repo), moved); err != nil {
		t.Fatal(err)
	}
	cfg.Factory.RepositoryPath, cfg.Repositories[0].RepositoryPath = moved, moved
	if got := assemble(t, cfg, Request{SchemaVersion: Version}); got.Digest != packet.Digest {
		t.Fatal("local repository path or worktree state affected the packet digest")
	}
	cfg.Role = Reviewer
	review := assemble(t, cfg, Request{SchemaVersion: Version})
	if review.Role.ID != Reviewer || review.Role.WorktreeAccess != "read-only" ||
		review.Role.Instructions != "trusted reviewer" || review.Digest == packet.Digest {
		t.Fatalf("reviewer role not independently pinned: %+v", review.Role)
	}
}

func TestContextStatesAndReadGrant(t *testing.T) {
	factory := newFactory(t)
	subjectRepo := newRepo(t)
	subjectRepo.write(t, "lexical.md", "SQLite recovery documentation")
	subjectRepo.write(t, "irrelevant.md", "unrelated")
	subjectRepo.write(t, "big.md", strings.Repeat("a", MaxBlobBytes+1))
	subjectRepo.write(t, "docs/note.md", "only an exact path is permitted")
	if err := os.Symlink("docs/note.md", filepath.Join(string(subjectRepo), "symlink.md")); err != nil {
		t.Fatal(err)
	}
	foreign := newRepo(t)
	foreign.write(t, "allowed.md", "SQLite context only")
	foreign.write(t, "forbidden.md", "SQLite context must not escape scope")
	foreignRev := foreign.commit(t)
	subjectRepo.command(t, "add", ".")
	subjectRepo.command(t, "update-index", "--add", "--cacheinfo", "160000,"+foreignRev+",linked")
	subjectRev := subjectRepo.commitStaged(t)

	localScope, foreignScope := scope("local"), scope("foreign")
	cfg := Config{SchemaVersion: Version, Role: Builder, Subject: localScope, Factory: factory,
		Repositories: []Pin{
			{Scope: localScope, RepositoryPath: string(subjectRepo), Revision: subjectRev,
				ContextPaths: []string{"lexical.md", "irrelevant.md", "missing.md", "big.md", "docs/*.md", "symlink.md", "linked"}},
			{Scope: foreignScope, RepositoryPath: string(foreign), Revision: foreignRev,
				ContextPaths: []string{"allowed.md", "forbidden.md"}},
		},
		ReadGrants: []ReadGrant{{From: localScope, To: foreignScope, Paths: []string{"allowed.md"}}},
	}
	req := Request{SchemaVersion: Version, Query: "SQLite recovery", Sources: []Source{
		{Scope: foreignScope, Path: "forbidden.md"},
		{Scope: foreignScope, Path: "allowed.md"},
		{Scope: localScope, Path: "lexical.md"},
		{Scope: localScope, Path: "irrelevant.md"},
		{Scope: localScope, Path: "missing.md"},
		{Scope: localScope, Path: "big.md"},
		{Scope: localScope, Path: "docs/*.md"},
		{Scope: localScope, Path: "symlink.md"},
		{Scope: localScope, Path: "linked"},
		{Scope: scope("unknown"), Path: "allowed.md"},
	}}
	packet := assemble(t, cfg, req)
	if packet.Subject != localScope || len(packet.Skills) != 0 ||
		packet.Results[0].Source.Path != "lexical.md" || packet.Results[0].MatchScore != 2 ||
		packet.Results[1].Source.Path != "allowed.md" || packet.Results[1].MatchScore != 1 {
		t.Fatalf("clear lexical ordering or subject boundary lost: %+v", packet)
	}
	for _, result := range packet.Results {
		want := map[string]string{
			"lexical.md": Available, "allowed.md": Available, "forbidden.md": Denied, "irrelevant.md": Unmatched,
			"missing.md": Missing, "big.md": BudgetExceeded, "docs/*.md": Missing, "symlink.md": Denied, "linked": Denied,
		}[result.Source.Path]
		if result.Source.Scope == scope("unknown") {
			want = Denied
		}
		if result.Status != want || (want != Available && result.Content != "") {
			t.Fatalf("wrong availability or unapproved disclosure for %+v: want %s", result, want)
		}
		if want == Available && (result.Citation.Scope != result.Source.Scope || result.Citation.Revision != result.Source.Revision ||
			result.Citation.SHA256 != contracts.SHA256([]byte(result.Content)) || result.Citation.ObjectID == "") {
			t.Fatalf("missing or wrong content citation: %+v", result)
		}
	}
	slices.Reverse(req.Sources)
	if actual := assemble(t, cfg, req); actual.Digest != packet.Digest {
		t.Fatal("source input order affected stable ranked digest")
	}
	cfg.ReadGrants = nil
	for _, result := range assemble(t, cfg, req).Results {
		if result.Source.Scope == foreignScope && (result.Status != Denied || result.Citation != nil || result.Content != "") {
			t.Fatalf("cross-repository path was read without a grant: %+v", result)
		}
	}
}

func TestContextRejectsAmbiguousAuthorityAndBounds(t *testing.T) {
	factory := newFactory(t)
	target := newRepo(t)
	for _, name := range []string{"a.md", "b.md", "c.md", "d.md"} {
		target.write(t, name, strings.Repeat("x", MaxBlobBytes))
	}
	rev := target.commit(t)
	subject := scope("target")
	pin := Pin{Scope: subject, RepositoryPath: string(target), Revision: rev, ContextPaths: []string{"a.md", "b.md", "c.md", "d.md"}}
	cfg := Config{SchemaVersion: Version, Role: Builder, Subject: subject, Factory: factory, Repositories: []Pin{pin}}
	req := Request{SchemaVersion: Version}
	packet := assemble(t, cfg, req)
	if packet.Results[3].Status != BudgetExceeded || packet.Results[3].Content != "" || packet.Results[3].Citation == nil ||
		packet.Results[2].Status != Available {
		t.Fatalf("ranked source budget was not enforced: %+v", packet.Results[3])
	}

	cfg.Factory.Revision = "HEAD"
	assertCode(t, cfg, req, contracts.CodeInvalid)

	cfg.Factory = factory
	cfg.Repositories = append(cfg.Repositories, pin)
	assertCode(t, cfg, req, contracts.CodeConflict)

	cfg.Repositories = []Pin{pin}
	cfg.Factory.Skills = []string{"same", "same"}
	assertCode(t, cfg, req, contracts.CodeInvalid)

	cfg.Factory = factory
	req.Sources = []Source{{Scope: subject, Path: "../outside"}}
	assertCode(t, cfg, req, contracts.CodeInvalid)

	req.Sources = []Source{{Scope: subject, Path: "a.md"}, {Scope: subject, Path: "a.md", Revision: rev}}
	assertCode(t, cfg, req, contracts.CodeInvalid)
}

type testRepo string

func newRepo(t *testing.T) testRepo {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := testRepo(path)
	r.command(t, "init", "--template=", "--initial-branch=main", "--object-format=sha256")
	return r
}

func (r testRepo) command(t *testing.T, args ...string) string {
	t.Helper()
	data, err := git(context.Background(), string(r), 4096, args...)
	if err != nil {
		t.Fatal(err)
	}
	return trimGitLine(data)
}

func (r testRepo) write(t *testing.T, path, content string) {
	t.Helper()
	target := filepath.Join(string(r), filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (r testRepo) commit(t *testing.T) string {
	t.Helper()
	r.command(t, "add", ".")
	return r.commitStaged(t)
}

func (r testRepo) commitStaged(t *testing.T) string {
	t.Helper()
	r.command(t, "-c", "user.name=Factory Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--no-gpg-sign", "-m", "fixture")
	return r.command(t, "rev-parse", "--verify", "HEAD")
}

func newFactory(t *testing.T) Pin {
	r := newRepo(t)
	r.write(t, "profiles/roles/builder.json", roleJSON(Builder, "candidate-write", "trusted builder"))
	return Pin{Scope: scope("factory"), RepositoryPath: string(r), Revision: r.commit(t)}
}

func roleJSON(id, access, instructions string) string {
	return `{"schema_version":1,"id":"` + id + `","instructions":"` + instructions + `","worktree_access":"` + access + `"}`
}

func scope(repo string) contracts.Scope {
	return contracts.Scope{ProjectID: "test", RepositoryID: repo, SourceID: "native"}
}

func assemble(t *testing.T, cfg Config, req Request) Packet {
	t.Helper()
	got, err := Assemble(context.Background(), cfg, req)
	if err != nil {
		t.Fatal(err)
	}
	if !contracts.IsDigest(got.Digest) {
		t.Fatalf("invalid packet digest %q", got.Digest)
	}
	return got
}

func assertCode(t *testing.T, cfg Config, req Request, code string) {
	t.Helper()
	_, err := Assemble(context.Background(), cfg, req)
	var rejection *contracts.Error
	if !errors.As(err, &rejection) || rejection.Code != code {
		t.Fatalf("wanted %s, got %v", code, err)
	}
}
