package profiles

import (
	"cmp"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	resolved "github.com/joel-n6/NW-Agentic-Software-Factory/internal/context"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

var slug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Compile consumes a fresh packet from trusted context assembly. The digest
// checks integrity, while the operator's Git pin selection establishes trust.
func Compile(req Request, packet resolved.Packet) (Bundle, error) {
	if err := req.Launch.Validate(); err != nil {
		return Bundle{}, err
	}
	if req.SchemaVersion != Version || req.ProfileRevision < 1 ||
		!contracts.IsDigest(req.PolicySHA256) || !opaque(req.SubjectRevision) {
		return Bundle{}, contracts.Reject(contracts.CodeInvalid, "unsupported profile version, harness pin, policy digest, or subject revision")
	}
	claude := req.ModelRoute == ModelAnthropicOffline
	if req.MCPRoute != MCPDisabled || !validHarness(req) {
		return Bundle{}, contracts.Reject(contracts.CodeInvalid, "unsupported harness pin, model, model route, or MCP route")
	}
	capabilities, err := compileCapabilities(req.RequiredCapabilities, req.OptionalCapabilities)
	if err != nil {
		return Bundle{}, err
	}
	if err := validatePacket(req.Launch.Scope, req.SubjectRevision, packet, claude); err != nil {
		return Bundle{}, err
	}

	launchDigest, err := contracts.Digest(req.Launch)
	if err != nil {
		return Bundle{}, err
	}
	skills, files, err := compileSkills(packet, req.SubjectRevision, claude)
	if err != nil {
		return Bundle{}, err
	}
	config := file{path: "config.toml", content: codexConfig(req.Model)}
	harness, layout := "codex", nativeLayout(req.Model)
	route := ModelRoute{
		ID: ModelResponsesHTTP, Protocol: "openai-responses", Transport: "https",
		AuthMode: "api-key", Upstream: upstream, Model: req.Model,
	}
	if claude {
		config = file{path: "settings.json", content: "{}\n"}
		harness, layout, route = claudeHarness, claudeReviewLayout(launchDigest, skills), claudeReviewRoute()
	}
	files = append(files, config, file{path: "instructions.md", content: packet.Role.Instructions})
	slices.SortFunc(files, func(a, b file) int { return cmp.Compare(a.path, b.path) })
	inputs := make([]Input, 0, len(files))
	for _, f := range files {
		inputs = append(inputs, Input{Path: f.path, SHA256: contracts.SHA256([]byte(f.content)), Bytes: len(f.content)})
	}
	manifest := Manifest{
		SchemaVersion: Version, Directory: "launch-" + launchDigest, Launch: req.Launch,
		SubjectRevision: req.SubjectRevision, ProfileRevision: req.ProfileRevision, Harness: harness, HarnessPlatform: "linux-arm64",
		HarnessVersion: req.HarnessVersion, HarnessSHA256: req.HarnessSHA256, PolicySHA256: req.PolicySHA256,
		ContextSHA256: packet.Digest, Role: packet.Role.ID, RoleSource: packet.Role.Citation,
		WorktreeAccess: packet.Role.WorktreeAccess, Capabilities: capabilities, Skills: skills, Inputs: inputs,
		ModelRoute: route, MCPRoute: MCPDisabled, Layout: layout,
		NativeQualification: "unverified",
	}
	if claude {
		if !validClaudeStaticText(packet.Role.Instructions) {
			return Bundle{}, contracts.Reject(contracts.CodeInvalid, "Claude reviewer instructions must use static text")
		}
		if _, err := manifest.ClaudeReviewBinding(); err != nil {
			return Bundle{}, err
		}
	}
	manifest.Digest, err = contracts.Digest(manifest)
	return Bundle{manifest: manifest, files: files}, err
}

func validHarness(req Request) bool {
	switch req.ModelRoute {
	case ModelResponsesHTTP:
		return req.HarnessVersion == CodexVersion && req.HarnessSHA256 == CodexSHA256 &&
			(req.Model == CodexModel || req.Model == contracts.PublicTaskLunaModel)
	case ModelAnthropicOffline:
		return req.HarnessVersion == contracts.ClaudeSmokeVersion && req.HarnessSHA256 == contracts.ClaudeSmokeSHA256 &&
			req.Model == contracts.ClaudeSmokeModel
	default:
		return false
	}
}

func compileCapabilities(required, optional []string) ([]Capability, error) {
	if len(required)+len(optional) > 16 {
		return nil, contracts.Reject(contracts.CodeInvalid, "capability declarations exceed the limit")
	}
	result := make([]Capability, 0, len(required)+len(optional))
	seen := make(map[string]bool)
	for _, list := range []struct {
		names    []string
		required bool
	}{{required, true}, {optional, false}} {
		for _, name := range list.names {
			if !validSlug(name) || seen[name] {
				return nil, contracts.Reject(contracts.CodeInvalid, "invalid or conflicting capability declaration")
			}
			seen[name] = true
			status := "declared"
			switch name {
			case CapabilityScopedSkills, CapabilityRoleInstructions, CapabilityModelHTTP,
				CapabilityMCPDisabled, CapabilityAmbientMasks:
			default:
				if list.required {
					return nil, contracts.Reject(contracts.CodeInvalid, "required capability is unsupported: "+name)
				}
				status = "unsupported"
			}
			result = append(result, Capability{Name: name, Required: list.required, Status: status})
		}
	}
	slices.SortFunc(result, func(a, b Capability) int { return cmp.Compare(a.Name, b.Name) })
	return result, nil
}

func validatePacket(subject contracts.Scope, subjectRevision string, packet resolved.Packet, claude bool) error {
	if packet.SchemaVersion != resolved.Version || packet.Subject != subject || len(packet.Query) > 256 ||
		!validText(packet.Query) || len(packet.Skills) > resolved.MaxSkills || len(packet.Results) > resolved.MaxSources {
		return contracts.Reject(contracts.CodeInvalid, "unsupported context packet or mismatched launch scope")
	}
	role := packet.Role
	if role.SchemaVersion != resolved.Version ||
		!(role.ID == resolved.Builder && role.WorktreeAccess == "candidate-write" ||
			role.ID == resolved.Reviewer && role.WorktreeAccess == "read-only") ||
		!validContent(role.Instructions) || !validCitation(role.Citation) ||
		role.Citation.Path != "profiles/roles/"+role.ID+".json" {
		return contracts.Reject(contracts.CodeInvalid, "invalid resolved role or role citation")
	}
	totalBytes := len(role.Instructions)
	for _, skill := range packet.Skills {
		validName := validSlug(skill.Name)
		if claude {
			validName = contracts.IsSlug(skill.Name)
		}
		if !validName || !validContent(skill.Content) || !validCitation(skill.Citation) {
			return contracts.Reject(contracts.CodeInvalid, "invalid resolved skill or citation")
		}
		totalBytes += len(skill.Content)
	}
	for _, result := range packet.Results {
		if result.Source.Scope.Validate() != nil || !validRepoPath(result.Source.Path) ||
			(result.Source.Revision != "" && !opaque(result.Source.Revision)) {
			return contracts.Reject(contracts.CodeInvalid, "invalid resolved context source")
		}
		if result.Source.Scope == subject && result.Status != resolved.Stale && result.Status != resolved.Denied &&
			result.Source.Revision != subjectRevision {
			return contracts.Reject(contracts.CodeInvalid, "resolved context does not match the reviewed subject revision")
		}
		if citation := result.Citation; citation != nil && (!validCitation(*citation) ||
			citation.Scope != result.Source.Scope || citation.Path != result.Source.Path ||
			citation.Revision != result.Source.Revision) {
			return contracts.Reject(contracts.CodeInvalid, "resolved context does not match its source citation")
		}
		switch result.Status {
		case resolved.Available:
			if result.Citation == nil || len(result.Content) > resolved.MaxBlobBytes ||
				!utf8.ValidString(result.Content) || strings.ContainsRune(result.Content, 0) ||
				result.Citation.SHA256 != contracts.SHA256([]byte(result.Content)) {
				return contracts.Reject(contracts.CodeInvalid, "resolved context content does not match its citation")
			}
		case resolved.Unmatched, resolved.BudgetExceeded:
			// Oversized blobs are rejected before their contents can be cited.
			if result.Content != "" || (result.Status == resolved.Unmatched && result.Citation == nil) {
				return contracts.Reject(contracts.CodeInvalid, "filtered context does not match its source")
			}
		case resolved.Missing, resolved.Stale, resolved.Denied:
			if result.Citation != nil || result.Content != "" {
				return contracts.Reject(contracts.CodeInvalid, "unavailable context contains unexpected content or citation")
			}
		default:
			return contracts.Reject(contracts.CodeInvalid, "unknown context result status")
		}
		totalBytes += len(result.Content)
	}
	if totalBytes > resolved.MaxContentBytes {
		return contracts.Reject(contracts.CodeInvalid, "context packet exceeds its content budget")
	}
	expected := packet.Digest
	packet.Digest = ""
	actual, err := contracts.Digest(packet)
	if err != nil {
		return err
	}
	if !contracts.IsDigest(expected) || actual != expected {
		return contracts.Reject(contracts.CodeInvalid, "context packet digest does not match")
	}
	return nil
}

func validContent(s string) bool {
	return len(s) <= resolved.MaxBlobBytes && validText(s) && strings.TrimSpace(s) != ""
}

func validText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t'
	})
}

func validSlug(s string) bool {
	return len(s) <= 64 && slug.MatchString(s)
}

func opaque(s string) bool {
	return s != "" && len(s) <= 256 && utf8.ValidString(s) &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
}

func validRepoPath(path string) bool {
	return len(path) <= 512 && path != "." && fs.ValidPath(path) && !strings.Contains(path, "\\") &&
		!strings.ContainsFunc(path, unicode.IsControl)
}

func validCitation(c resolved.Citation) bool {
	return c.Scope.Validate() == nil && opaque(c.Revision) && opaque(c.ObjectID) &&
		validRepoPath(c.Path) && contracts.IsDigest(c.SHA256)
}

const upstream = "https://api.openai.com/v1"

func codexConfig(model string) string {
	return fmt.Sprintf(`forced_login_method = "api"
cli_auth_credentials_store = "ephemeral"
model = "%s"
model_provider = "factory_openai"
model_reasoning_effort = "low"
approval_policy = "never"
sandbox_mode = "read-only"
allow_login_shell = false
project_doc_max_bytes = 0
web_search = "disabled"
model_instructions_file = "%s/instructions.md"
mcp_servers = {}

[projects."%s"]
trust_level = "untrusted"

[model_providers.factory_openai]
name = "Factory OpenAI Responses HTTP"
base_url = "%s"
env_key = "CODEX_API_KEY"
wire_api = "responses"
supports_websockets = false
request_max_retries = 0
stream_max_retries = 0

[features]
unbounded_connection_retries = false
shell_tool = false
shell_snapshot = false
shell_snapshot_v2 = false
hooks = false
plugins = false
apps = false
enable_mcp_apps = false
memories = false

[skills]
include_instructions = true

[skills.bundled]
enabled = false

[shell_environment_policy]
inherit = "none"
ignore_default_excludes = false

[shell_environment_policy.set]
PATH = "/usr/bin:/bin"
HOME = "%s"
LC_ALL = "C"
`, model, workspace, repo, upstream, userHome)
}

func nativeLayout(model string) Layout {
	return Layout{
		Home: userHome, CodexHome: codexHome, WorkingDirectory: repo,
		ReadOnlyMounts: []Mount{
			{Source: "config.toml", Target: codexHome + "/config.toml"},
			{Source: "instructions.md", Target: workspace + "/instructions.md"},
			{Source: "skills", Target: userHome + "/.agents/skills"},
		},
		MaskPaths: []string{"/etc/codex", "/.agents/skills", "/run/.agents/skills",
			workspace + "/.agents/skills", repo + "/.agents/skills", repo + "/.codex"},
		RequiredExecOptions: []string{"--strict-config", "--ignore-rules", "--ephemeral", "--json",
			"--cd", repo, "--model", model},
	}
}
