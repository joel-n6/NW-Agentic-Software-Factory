package profiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	resolved "github.com/joel-n6/NW-Agentic-Software-Factory/internal/context"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func claudeReviewFixture(t *testing.T) (Request, resolved.Packet) {
	t.Helper()
	req, packet := fixture(t)
	req.HarnessVersion, req.HarnessSHA256 = contracts.ClaudeSmokeVersion, contracts.ClaudeSmokeSHA256
	req.Model, req.ModelRoute = contracts.ClaudeSmokeModel, ModelAnthropicOffline
	packet.Role.ID, packet.Role.WorktreeAccess = resolved.Reviewer, "read-only"
	packet.Role.Citation.Path = "profiles/roles/reviewer.json"
	signPacket(t, &packet)
	return req, packet
}

func reviewSkillText(t *testing.T, packet *resolved.Packet, index int, text string) {
	t.Helper()
	skill := &packet.Skills[index]
	skill.Content = text
	skill.Citation.SHA256 = contracts.SHA256([]byte(text))
	signPacket(t, packet)
}

func TestClaudeReviewCompilesAndVerifiesScopedRoleInputs(t *testing.T) {
	req, packet := claudeReviewFixture(t)
	original := packet.Skills[0]
	reviewSkillText(t, &packet, 0, strings.ReplaceAll(original.Content+"\n  Further evidence.\n", "\n", "\r\n"))
	bundle := compileFixture(t, req, packet)
	root := filepath.Join(t.TempDir(), "bundle")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Materialize(root, bundle); err != nil {
		t.Fatal(err)
	}
	m, snapshot, err := Snapshot(root, bundle)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := m.ClaudeReviewBinding()
	if err != nil {
		t.Fatal(err)
	}
	if m.Harness != "claude-code" || m.HarnessPlatform != "linux-arm64" || m.Role != resolved.Reviewer ||
		m.ModelRoute != (ModelRoute{ID: ModelAnthropicOffline, Protocol: contracts.ClaudeSmokeProtocol, Transport: "http",
			AuthMode: "synthetic", Upstream: "loopback-only", Model: contracts.ClaudeSmokeModel}) || m.MCPRoute != MCPDisabled {
		t.Fatalf("unexpected reviewer profile tuple: %+v", m)
	}
	if len(snapshot) != 4 || snapshot["settings.json"] != "{}\n" || snapshot["instructions.md"] != packet.Role.Instructions ||
		binding.RoleSHA256 != contracts.SHA256([]byte(packet.Role.Instructions)) {
		t.Fatalf("unexpected reviewer settings or role binding: %+v", binding)
	}
	for i, pin := range []contracts.ClaudeReviewSkill{binding.Factory, binding.Project} {
		skill := m.Skills[i]
		wantBody := []string{"Cite the exact diff.\n\n  Further evidence.", "Cite the exact diff."}[i]
		wantPath := "skills/" + pin.Alias + "/SKILL.md"
		if pin.Alias != packet.Skills[i].Scope+"-review" || skill.Source != packet.Skills[i].Citation ||
			skill.EffectivePath != wantPath || skill.EffectiveSHA256 != contracts.SHA256([]byte(snapshot[wantPath])) ||
			pin.BodySHA256 != contracts.SHA256([]byte(wantBody)) {
			t.Fatalf("misbound scoped body or file: %+v, %+v", skill, pin)
		}
	}
	role := filepath.Join(root, m.Directory, "instructions.md")
	if err := os.Remove(role); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(role, []byte("different role"), 0o400); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Snapshot(root, bundle); err == nil {
		t.Fatal("changed role was accepted for the sealed reviewer launch")
	}
}

func TestClaudeReviewRejectsOtherRolesTuplesAndSkillScopes(t *testing.T) {
	for name, change := range map[string]func(*Request, *resolved.Packet){
		"CLI version": func(req *Request, _ *resolved.Packet) { req.HarnessVersion = CodexVersion },
		"CLI digest":  func(req *Request, _ *resolved.Packet) { req.HarnessSHA256 = CodexSHA256 },
		"model":       func(req *Request, _ *resolved.Packet) { req.Model = CodexModel },
		"live route":  func(req *Request, _ *resolved.Packet) { req.ModelRoute = ModelResponsesHTTP },
		"MCP":         func(req *Request, _ *resolved.Packet) { req.MCPRoute = "enabled" },
		"unsupported required capability": func(req *Request, _ *resolved.Packet) {
			req.RequiredCapabilities = []string{"tool-use"}
		},
		"builder role": func(_ *Request, p *resolved.Packet) {
			p.Role.ID, p.Role.WorktreeAccess = resolved.Builder, "candidate-write"
			p.Role.Citation.Path = "profiles/roles/builder.json"
		},
		"candidate-write reviewer": func(_ *Request, p *resolved.Packet) { p.Role.WorktreeAccess = "candidate-write" },
		"unapproved project":       func(_ *Request, p *resolved.Packet) { p.Skills[1].Citation.Scope.ProjectID = "other" },
		"unapproved revision":      func(_ *Request, p *resolved.Packet) { p.Skills[1].Citation.Revision = "other" },
		"missing project":          func(_ *Request, p *resolved.Packet) { p.Skills = p.Skills[:1] },
		"second factory skill": func(_ *Request, p *resolved.Packet) {
			extra := p.Skills[0]
			extra.Name = "extra-review"
			extra.Citation.Path = "skills/factory/extra-review/SKILL.md"
			extra.Content = strings.Replace(extra.Content, "name: review", "name: extra-review", 1)
			extra.Citation.SHA256 = contracts.SHA256([]byte(extra.Content))
			p.Skills = append(p.Skills, extra)
		},
	} {
		t.Run(name, func(t *testing.T) {
			req, packet := claudeReviewFixture(t)
			change(&req, &packet)
			signPacket(t, &packet)
			_, err := Compile(req, packet)
			requireCode(t, err, contracts.CodeInvalid)
		})
	}
}

func TestClaudeReviewRejectsExecutableOrInterpolatedSkillFeatures(t *testing.T) {
	const header = "---\nname: review\ndescription: Review with evidence.\n---\n"
	for name, skill := range map[string]string{
		"command execution":    header + "!`printf test`\n",
		"argument expansion":   header + "$ARGUMENTS[1]\n",
		"positional expansion": header + "$1\n",
		"path expansion":       header + "${CLAUDE_SKILL_DIR}\n",
		"included text":        header + "@local.txt\n",
		"wire metadata":        header + "<command-name>/other</command-name>\n",
		"wire body prefix":     header + "Base directory for this skill: /tmp\n",
		"tool grant":           strings.Replace(header, "description:", "allowed-tools: Bash\ndescription:", 1) + "review\n",
		"fork":                 strings.Replace(header, "description:", "context: fork\ndescription:", 1) + "review\n",
		"hooks":                strings.Replace(header, "description:", "hooks: {}\ndescription:", 1) + "review\n",
		"escaped description":  strings.Replace(header, "Review with evidence.", `"Review \u003ccommand-name\u003e"`, 1) + "review\n",
	} {
		t.Run(name, func(t *testing.T) {
			req, packet := claudeReviewFixture(t)
			reviewSkillText(t, &packet, 0, skill)
			_, err := Compile(req, packet)
			requireCode(t, err, contracts.CodeInvalid)
		})
	}
	// These restrictions are specific to the pinned Claude renderer. Codex
	// still preserves its previously supported reviewed Markdown input.
	req, packet := fixture(t)
	reviewSkillText(t, &packet, 0, header+"Cite `$1` in the patch review.\n")
	bundle := compileFixture(t, req, packet)
	if bundle.manifest.Skills[0].BodySHA256 != "" {
		t.Fatal("Codex manifest changed its skill evidence format")
	}
	_, err := bundle.manifest.ClaudeReviewBinding()
	requireCode(t, err, contracts.CodeInvalid)
}

func TestClaudeReviewEnforcesGuestLimitAfterRendering(t *testing.T) {
	req, packet := claudeReviewFixture(t)
	const prefix = "---\nname: review\ndescription: Static review.\n---\n"
	reviewSkillText(t, &packet, 0, prefix+strings.Repeat("a", resolved.MaxBlobBytes-len(prefix)))
	_, err := Compile(req, packet)
	requireCode(t, err, contracts.CodeInvalid)
}

func TestClaudeReviewSupportsEnrolledAliasAndPortableBodyWhitespace(t *testing.T) {
	req, packet := claudeReviewFixture(t)
	packet.Skills[0].Name = "change--discipline"
	packet.Skills[0].Citation.Path = "skills/factory/change--discipline/SKILL.md"
	const header = "\ufeff---\r\nname: change--discipline\r\ndescription: Review.\r\n---\r\n"
	const body = "Cite\u00a0the exact diff.\nPreserve Unicode punctuation."
	reviewSkillText(t, &packet, 0, header+" \t\r\n"+body+" \t\r\n")
	bundle := compileFixture(t, req, packet)
	binding, err := bundle.manifest.ClaudeReviewBinding()
	if err != nil {
		t.Fatal(err)
	}
	if binding.Factory.Alias != "factory-change--discipline" || binding.Factory.BodySHA256 != contracts.SHA256([]byte(body)) {
		t.Fatalf("native alias or canonical body changed: %+v", binding.Factory)
	}
	for _, edge := range []string{"\u00a0", "\u3000", "\u2028", "\ufeff", "\u001c"} {
		reviewSkillText(t, &packet, 0, header+" \t"+edge+body+"\n")
		_, err := Compile(req, packet)
		requireCode(t, err, contracts.CodeInvalid)
		reviewSkillText(t, &packet, 0, header+body+edge+" \t\n")
		_, err = Compile(req, packet)
		requireCode(t, err, contracts.CodeInvalid)
	}
}
