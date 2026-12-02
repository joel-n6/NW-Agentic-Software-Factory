package profiles

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	resolved "github.com/joel-n6/NW-Agentic-Software-Factory/internal/context"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func fixture(t *testing.T) (Request, resolved.Packet) {
	t.Helper()
	subject := contracts.Scope{ProjectID: "project-a", RepositoryID: "repo-a", SourceID: "source-a"}
	factory := contracts.Scope{ProjectID: "factory", RepositoryID: "factory", SourceID: "source-factory"}
	role := resolved.RoleDefinition{SchemaVersion: 1, ID: resolved.Builder, WorktreeAccess: "candidate-write", Instructions: "Follow the approved task."}
	citation := func(scope contracts.Scope, path, content string) resolved.Citation {
		return resolved.Citation{Scope: scope, Revision: "opaque-revision", Path: path, ObjectID: "opaque-object", SHA256: contracts.SHA256([]byte(content))}
	}
	skill := "---\nname: review\ndescription: Review with evidence.\n---\nCite the exact diff.\n"
	packet := resolved.Packet{
		SchemaVersion: 1, Subject: subject,
		Role: resolved.Role{RoleDefinition: role, Citation: citation(factory, "profiles/roles/builder.json", "role bytes")},
		Skills: []resolved.Skill{
			{Scope: "factory", Name: "review", Content: skill, Citation: citation(factory, "skills/factory/review/SKILL.md", skill)},
			{Scope: "project", Name: "review", Content: skill, Citation: citation(subject, ".factory/skills/review/SKILL.md", skill)},
		},
		Query: "candidate prompt",
	}
	signPacket(t, &packet)
	request := Request{
		SchemaVersion: 1, ProfileRevision: 1,
		Launch: contracts.LaunchRef{Scope: subject, Run: contracts.RunRef{WorkflowID: "workflow", RunID: "run"},
			StepID: "build", AttemptID: "attempt", LaunchID: "launch-one"},
		HarnessVersion: CodexVersion, HarnessSHA256: CodexSHA256,
		PolicySHA256: strings.Repeat("a", 64), Model: CodexModel, ModelRoute: ModelResponsesHTTP,
		MCPRoute: MCPDisabled, RequiredCapabilities: []string{CapabilityScopedSkills, CapabilityModelHTTP},
		OptionalCapabilities: []string{"unsupported-sample"},
	}
	return request, packet
}

func signPacket(t *testing.T, packet *resolved.Packet) {
	t.Helper()
	packet.Digest = ""
	digest, err := contracts.Digest(*packet)
	if err != nil {
		t.Fatal(err)
	}
	packet.Digest = digest
}

func compileFixture(t *testing.T, req Request, packet resolved.Packet) Bundle {
	t.Helper()
	bundle, err := Compile(req, packet)
	if err != nil {
		t.Fatal(err)
	}
	return bundle
}

func TestCompileScopedSkillsAndDrift(t *testing.T) {
	req, packet := fixture(t)
	first := compileFixture(t, req, packet)
	req.RequiredCapabilities[0], req.RequiredCapabilities[1] = req.RequiredCapabilities[1], req.RequiredCapabilities[0]
	repeat := compileFixture(t, req, packet)
	if !reflect.DeepEqual(first, repeat) {
		t.Fatal("equivalent capability declarations changed the compiled bundle")
	}
	manifest := first.manifest
	if manifest.NativeQualification != "unverified" || manifest.MCPRoute != "disabled" || manifest.ModelRoute.Upstream != "https://api.openai.com/v1" {
		t.Fatalf("unexpected qualification or route: %#v", manifest)
	}
	if manifest.Capabilities[2].Status != "unsupported" || manifest.Capabilities[2].Required {
		t.Fatalf("optional capability was claimed: %#v", manifest.Capabilities)
	}
	for i, expected := range []string{"factory-review", "project-review"} {
		skill := manifest.Skills[i]
		if skill.NativeAlias != expected || skill.Source != packet.Skills[i].Citation ||
			skill.EffectiveSHA256 == skill.Source.SHA256 {
			t.Fatalf("incorrect source/effective skill binding: %#v", skill)
		}
	}
	for _, f := range first.files {
		if strings.Contains(f.content, packet.Query) {
			t.Fatal("candidate text was promoted to native configuration")
		}
	}
	req.ProfileRevision = 2
	drift := compileFixture(t, req, packet)
	if drift.manifest.Digest == manifest.Digest || drift.manifest.Directory != manifest.Directory {
		t.Fatal("profile revision did not change digest while keeping the same launch reservation")
	}
	req.Launch.LaunchID = "launch-two"
	newLaunch := compileFixture(t, req, packet)
	req.Launch.LaunchID = "launch-three"
	req.ProfileRevision = 1
	rollback := compileFixture(t, req, packet)
	if newLaunch.manifest.Directory == rollback.manifest.Directory || !reflect.DeepEqual(first.files, rollback.files) {
		t.Fatal("rollback must reproduce the original native bytes in a new launch")
	}
}

func TestCompileRejectsInvalidInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *Request, *resolved.Packet)
	}{
		{"schema", func(_ *testing.T, r *Request, _ *resolved.Packet) { r.SchemaVersion++ }},
		{"binary", func(_ *testing.T, r *Request, _ *resolved.Packet) { r.HarnessSHA256 = strings.Repeat("0", 64) }},
		{"model route", func(_ *testing.T, r *Request, _ *resolved.Packet) { r.ModelRoute = "unexpected" }},
		{"MCP route", func(_ *testing.T, r *Request, _ *resolved.Packet) { r.MCPRoute = "enabled" }},
		{"unsupported required", func(_ *testing.T, r *Request, _ *resolved.Packet) { r.RequiredCapabilities = []string{"shell-tool"} }},
		{"conflicting declarations", func(_ *testing.T, r *Request, _ *resolved.Packet) { r.OptionalCapabilities = r.RequiredCapabilities }},
		{"packet drift", func(_ *testing.T, _ *Request, p *resolved.Packet) { p.Query = "new input" }},
		{"launch mismatch", func(_ *testing.T, r *Request, _ *resolved.Packet) { r.Launch.Scope.ProjectID = "other" }},
		{"unexpected citation", func(t *testing.T, _ *Request, p *resolved.Packet) {
			p.Skills[0].Citation.Path = "other/SKILL.md"
			signPacket(t, p)
		}},
		{"skill drift", func(t *testing.T, _ *Request, p *resolved.Packet) {
			p.Skills[0].Content += "Unreviewed content."
			signPacket(t, p)
		}},
		{"native metadata", func(t *testing.T, _ *Request, p *resolved.Packet) {
			skill := &p.Skills[0]
			skill.Content = strings.Replace(skill.Content, "description:", "allowed-tools: shell\ndescription:", 1)
			skill.Citation.SHA256 = contracts.SHA256([]byte(skill.Content))
			signPacket(t, p)
		}},
		{"duplicate skill", func(t *testing.T, _ *Request, p *resolved.Packet) {
			p.Skills = append(p.Skills, p.Skills[0])
			signPacket(t, p)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, packet := fixture(t)
			tc.change(t, &req, &packet)
			_, err := Compile(req, packet)
			requireCode(t, err, contracts.CodeInvalid)
		})
	}
}

func TestMaterializePrivateLaunchAndRefuseReplacement(t *testing.T) {
	req, packet := fixture(t)
	root := filepath.Join(t.TempDir(), "output")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	bundle := compileFixture(t, req, packet)
	m, err := Materialize(root, bundle)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(root, m.Directory)
	for _, input := range m.Inputs {
		path := filepath.Join(base, input.Path)
		bytes, err := os.ReadFile(path)
		if err != nil || len(bytes) != input.Bytes || contracts.SHA256(bytes) != input.SHA256 {
			t.Fatalf("incorrect staged input %s: %v", input.Path, err)
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode() != 0o400 {
			t.Fatalf("incorrect staged file mode %s: %v", input.Path, err)
		}
	}
	saved, err := os.ReadFile(filepath.Join(base, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var actual Manifest
	if err := json.Unmarshal(saved, &actual); err != nil || !reflect.DeepEqual(m, actual) {
		t.Fatalf("incorrect disk manifest: %v", err)
	}
	req.ProfileRevision++
	_, err = Materialize(root, compileFixture(t, req, packet))
	requireCode(t, err, contracts.CodeConflict)
	final, err := os.ReadFile(filepath.Join(base, "manifest.json"))
	if err != nil || string(saved) != string(final) {
		t.Fatalf("existing launch manifest changed: %v", err)
	}

	req.Launch.LaunchID = "symlink-victim"
	bundle = compileFixture(t, req, packet)
	victim := t.TempDir()
	if err := os.Symlink(victim, filepath.Join(root, bundle.manifest.Directory)); err != nil {
		t.Fatal(err)
	}
	_, err = Materialize(root, bundle)
	requireCode(t, err, contracts.CodeConflict)
	victimEntries, err := os.ReadDir(victim)
	if err != nil || len(victimEntries) != 0 {
		t.Fatalf("existing symlink destination changed: %v", err)
	}
	if err := os.Symlink(victim, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	_, err = Materialize(filepath.Join(root, "alias"), bundle)
	requireCode(t, err, contracts.CodeInvalid)
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = Materialize(filepath.Join(root, "nested"), bundle)
	requireCode(t, err, contracts.CodeInvalid)
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var typed *contracts.Error
	if !errors.As(err, &typed) || typed.Code != code {
		t.Fatalf("wanted %s, got %v", code, err)
	}
}
