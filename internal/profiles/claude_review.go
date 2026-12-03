package profiles

import (
	"strings"

	resolved "github.com/joel-n6/NW-Agentic-Software-Factory/internal/context"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const claudeHarness = "claude-code"

func claudeReviewRoute() ModelRoute {
	return ModelRoute{
		ID: ModelAnthropicOffline, Protocol: contracts.ClaudeSmokeProtocol, Transport: "http",
		AuthMode: "synthetic", Upstream: "loopback-only", Model: contracts.ClaudeSmokeModel,
	}
}

// ClaudeReviewBinding selects the launch-bound reviewer input hashes from an
// already compiled or verified manifest. Callers must first verify its files.
func (m Manifest) ClaudeReviewBinding() (contracts.ClaudeReviewBinding, error) {
	err := contracts.Reject(contracts.CodeInvalid, "Claude profile requires the read-only role and one reviewed skill per scope")
	var binding contracts.ClaudeReviewBinding
	if m.SchemaVersion != Version || m.Harness != claudeHarness || m.HarnessPlatform != "linux-arm64" ||
		m.HarnessVersion != contracts.ClaudeSmokeVersion || m.HarnessSHA256 != contracts.ClaudeSmokeSHA256 ||
		m.ModelRoute != claudeReviewRoute() || m.MCPRoute != MCPDisabled || m.Role != resolved.Reviewer ||
		m.WorktreeAccess != "read-only" || len(m.Skills) != 2 {
		return binding, err
	}
	for _, input := range m.Inputs {
		if input.Path == "instructions.md" {
			if binding.RoleSHA256 != "" {
				return contracts.ClaudeReviewBinding{}, err
			}
			binding.RoleSHA256 = input.SHA256
		}
	}
	for _, skill := range m.Skills {
		pin := contracts.ClaudeReviewSkill{Alias: skill.NativeAlias, BodySHA256: skill.BodySHA256}
		switch skill.Scope {
		case "factory":
			binding.Factory = pin
		case "project":
			binding.Project = pin
		}
	}
	if err := binding.Validate(); err != nil {
		return contracts.ClaudeReviewBinding{}, err
	}
	return binding, nil
}

func claudeSkillBodySHA256(rendered string) string {
	_, body, _ := strings.Cut(strings.TrimPrefix(rendered, "---\n"), "\n---\n")
	// The guest uses the same ASCII edge trim before comparing Messages
	// content. The manifest also pins the entire rendered file.
	return contracts.SHA256([]byte(trimClaudeSkillBody(body)))
}

func trimClaudeSkillBody(body string) string {
	return strings.Trim(body, " \t\n")
}

func validClaudeStaticText(text string) bool {
	return !strings.ContainsAny(text, "$!`@<>\r\ufeff") && !strings.Contains(text, "Base directory for this skill:")
}

func claudeReviewLayout(digest string, skills []Skill) Layout {
	factory, project := workspace+"/factory-pack", workspace+"/project-pack"
	mounts := []Mount{
		{Source: "settings.json", Target: repo + "/.claude/settings.json"},
		{Source: "instructions.md", Target: workspace + "/instructions.md"},
	}
	for _, skill := range skills {
		mounts = append(mounts, Mount{Source: skill.EffectivePath,
			Target: workspace + "/" + skill.Scope + "-pack/.claude/skills/" + skill.NativeAlias + "/SKILL.md"})
	}
	return Layout{
		Home: "/run/factory-" + digest, WorkingDirectory: repo, ReadOnlyMounts: mounts,
		MaskPaths: []string{"/etc/claude-code"},
		RequiredExecOptions: []string{"--bare", "-p", "--input-format", "stream-json", "--tools", "",
			"--setting-sources", "project", "--strict-mcp-config", "--no-session-persistence",
			"--add-dir", factory, project, "--model", contracts.ClaudeSmokeModel},
	}
}
