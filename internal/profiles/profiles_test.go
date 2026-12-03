package profiles

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
		SchemaVersion: 1, ProfileRevision: 1, SubjectRevision: "opaque-revision",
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
	initialSubjectRevision := req.SubjectRevision
	req.SubjectRevision = "next-reviewed-revision"
	revised := packet
	revised.Skills = slices.Clone(packet.Skills)
	projectSkill := &revised.Skills[1]
	projectSkill.Content += "Record verification results separately.\n"
	projectSkill.Citation.Revision = req.SubjectRevision
	projectSkill.Citation.SHA256 = contracts.SHA256([]byte(projectSkill.Content))
	signPacket(t, &revised)
	newLaunch := compileFixture(t, req, revised)
	if reflect.DeepEqual(first.files, newLaunch.files) {
		t.Fatal("a changed reviewed skill must change the native inputs")
	}

	req.Launch.LaunchID = "launch-three"
	req.ProfileRevision = 1
	req.SubjectRevision = initialSubjectRevision
	rollback := compileFixture(t, req, packet)
	if newLaunch.manifest.Directory == rollback.manifest.Directory ||
		rollback.manifest.SubjectRevision != first.manifest.SubjectRevision ||
		rollback.manifest.ContextSHA256 != first.manifest.ContextSHA256 ||
		!reflect.DeepEqual(first.files, rollback.files) {
		t.Fatal("rollback must reproduce the original reviewed native inputs in a new launch")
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

func TestCompiledProfileBindsReviewedSubjectRevision(t *testing.T) {
	req, packet := fixture(t)
	// Self-development can use two revisions of the same repository identity.
	packet.Role.Citation.Scope = packet.Subject
	packet.Skills[0].Citation.Scope = packet.Subject
	packet.Skills[1].Citation.Revision = "subject-pin-one"
	req.SubjectRevision = "subject-pin-one"
	signPacket(t, &packet)
	first := compileFixture(t, req, packet)
	if first.manifest.SubjectRevision != req.SubjectRevision ||
		first.manifest.RoleSource.Revision != "opaque-revision" ||
		first.manifest.Skills[1].Source.Revision != req.SubjectRevision {
		t.Fatal("profile failed to preserve distinct factory and project pins")
	}
	req.SubjectRevision = "subject-pin-two"
	_, err := Compile(req, packet)
	requireCode(t, err, contracts.CodeInvalid)

	// Even with zero project context or selected skills, the reviewed base
	// stays independently bound to this launch's manifest.
	packet.Skills = packet.Skills[:1]
	signPacket(t, &packet)
	changed := compileFixture(t, req, packet)
	req.SubjectRevision = "subject-pin-three"
	revised := compileFixture(t, req, packet)
	if changed.manifest.ContextSHA256 != revised.manifest.ContextSHA256 ||
		changed.manifest.Digest == revised.manifest.Digest ||
		changed.manifest.Directory != revised.manifest.Directory {
		t.Fatal("changed subject pin must change the sealed manifest without replacing the launch reservation")
	}
}

func TestCompileAcceptsF04OptionalContextOutcomes(t *testing.T) {
	req, packet := fixture(t)
	pin := packet.Skills[1].Citation
	pin.Path = "source.md"
	pin.SHA256 = contracts.SHA256([]byte("section\fbreak"))
	packet.Results = []resolved.Result{
		{Source: resolved.Source{Scope: packet.Subject, Revision: req.SubjectRevision, Path: "large.md"}, Status: resolved.BudgetExceeded},
		{Source: resolved.Source{Scope: packet.Subject, Revision: "unreviewed", Path: "stale.md"}, Status: resolved.Stale},
		{Source: resolved.Source{Scope: packet.Subject, Revision: req.SubjectRevision, Path: pin.Path}, Status: resolved.Available, Citation: &pin, Content: "section\fbreak"},
	}
	signPacket(t, &packet)
	compileFixture(t, req, packet)

	packet.Results[2].Source.Revision, pin.Revision = "other-reviewed-base", "other-reviewed-base"
	signPacket(t, &packet)
	_, err := Compile(req, packet)
	requireCode(t, err, contracts.CodeInvalid)

	packet.Results[2].Source.Revision, pin.Revision = req.SubjectRevision, req.SubjectRevision
	packet.Results[0].Status = resolved.Unmatched
	signPacket(t, &packet)
	_, err = Compile(req, packet)
	requireCode(t, err, contracts.CodeInvalid)
}

func TestSkillDescriptionRejectsUnsupportedYAMLAndRendersQuotedProse(t *testing.T) {
	for _, value := range []string{"[some, values]", "&anchor description", "!custom description", "|", "true", "'unsupported quoting'"} {
		skill := resolved.Skill{Name: "sample", Content: "---\nname: sample\ndescription: " + value + "\n---\nSkill body.\n"}
		_, err := renderSkill(skill, "factory-sample", false)
		requireCode(t, err, contracts.CodeInvalid)
	}
	for _, value := range []string{`"role: evidence & tools"`, "role: evidence & tools"} {
		skill := resolved.Skill{Name: "sample", Content: "---\nname: sample\ndescription: " + value + "\n---\nSkill body.\n"}
		want := "---\nname: factory-sample\ndescription: \"role: evidence \\u0026 tools\"\n---\nSkill body.\n"
		got, err := renderSkill(skill, "factory-sample", false)
		if err != nil || got != want {
			t.Fatalf("quoted native description = %q, %v", got, err)
		}
	}
}

func TestReturnedProfileCannotMutateSealedBundle(t *testing.T) {
	req, packet := fixture(t)
	bundle := compileFixture(t, req, packet)
	root := filepath.Join(t.TempDir(), "bundle")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	receipt, err := Materialize(root, bundle)
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(filepath.Join(root, receipt.Directory, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	receipt.Capabilities[0].Status = "modified"
	receipt.Skills[0].NativeAlias = "modified"
	receipt.Inputs[0].Path = "modified"
	receipt.Layout.ReadOnlyMounts[0].Target = "modified"
	receipt.Layout.MaskPaths[0] = "modified"
	receipt.Layout.RequiredExecOptions[0] = "modified"
	repeat := filepath.Join(t.TempDir(), "replica")
	if err := os.Mkdir(repeat, 0o700); err != nil {
		t.Fatal(err)
	}
	unchanged, err := Materialize(repeat, bundle)
	if err != nil {
		t.Fatal(err)
	}
	next, err := os.ReadFile(filepath.Join(repeat, unchanged.Directory, "manifest.json"))
	if err != nil || string(first) != string(next) {
		t.Fatalf("editing a returned manifest changed the sealed bundle: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, receipt.Directory, ".manifest.pending")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected staged manifest after publication: %v", err)
	}
}

func TestProfileOutputRefusesHarnessDirectoryAliases(t *testing.T) {
	req, packet := fixture(t)
	bundle := compileFixture(t, req, packet)
	for _, alias := range []string{".CoDeX", ".AgEnTs", ".GiT"} {
		ancestor := filepath.Join(t.TempDir(), alias)
		nested := filepath.Join(ancestor, "private")
		if err := os.MkdirAll(nested, 0o700); err != nil {
			t.Fatal(err)
		}
		_, err := Materialize(nested, bundle)
		requireCode(t, err, contracts.CodeInvalid)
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
