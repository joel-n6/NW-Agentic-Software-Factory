// Package profiles compiles operator-approved inputs for a pinned native harness.
// It describes the runner prerequisites and performs no launch or authorization.
package profiles

import (
	resolved "github.com/joel-n6/NW-Agentic-Software-Factory/internal/context"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	Version               = 1
	CodexVersion          = contracts.CodexSmokeVersion
	CodexSHA256           = contracts.CodexSmokeSHA256
	CodexModel            = contracts.CodexSmokeModel
	ModelResponsesHTTP    = "openai-responses-http"
	ModelAnthropicOffline = "anthropic-messages-offline"
	MCPDisabled           = "disabled"

	CapabilityScopedSkills     = "scoped-skills"
	CapabilityRoleInstructions = "role-instructions"
	CapabilityModelHTTP        = "model-http"
	CapabilityMCPDisabled      = "mcp-disabled"
	CapabilityAmbientMasks     = "ambient-masks"

	workspace = "/run/factory-work"
	userHome  = workspace + "/home"
	codexHome = workspace + "/codex-home"
	repo      = workspace + "/repo"
)

// Request must come from reviewed operator inputs. Task text, candidate files
// and retrieved context have no authority to select its values. SubjectRevision
// is populated from the verified operator pin after decoding.
type Request struct {
	SchemaVersion        int                 `json:"schema_version"`
	Launch               contracts.LaunchRef `json:"launch"`
	SubjectRevision      string              `json:"-"`
	ProfileRevision      int                 `json:"profile_revision"`
	HarnessVersion       string              `json:"harness_version"`
	HarnessSHA256        string              `json:"harness_sha256"`
	PolicySHA256         string              `json:"policy_sha256"`
	Model                string              `json:"model"`
	ModelRoute           string              `json:"model_route"`
	MCPRoute             string              `json:"mcp_route"`
	RequiredCapabilities []string            `json:"required_capabilities,omitempty"`
	OptionalCapabilities []string            `json:"optional_capabilities,omitempty"`
}

type Capability struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
	// Status is declared or unsupported. It is not a capability grant or an
	// observation from a running harness.
	Status string `json:"status"`
}

type ModelRoute struct {
	ID        string `json:"id"`
	Protocol  string `json:"protocol"`
	Transport string `json:"transport"`
	AuthMode  string `json:"auth_mode"`
	Upstream  string `json:"upstream"`
	Model     string `json:"model"`
}

type Skill struct {
	Scope           string            `json:"scope"`
	Name            string            `json:"name"`
	NativeAlias     string            `json:"native_alias"`
	Source          resolved.Citation `json:"source"`
	EffectivePath   string            `json:"effective_path"`
	EffectiveSHA256 string            `json:"effective_sha256"`
	BodySHA256      string            `json:"body_sha256,omitempty"`
}

type Input struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}

type Mount struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

// Layout is a list of requirements for a later runner. ReadOnlyMounts select
// paths relative to the bundle directory. MaskPaths must be applied before
// starting the harness. A runner must verify the layout before execution.
type Layout struct {
	Home                string   `json:"home"`
	CodexHome           string   `json:"codex_home,omitempty"`
	WorkingDirectory    string   `json:"working_directory"`
	ReadOnlyMounts      []Mount  `json:"read_only_mounts"`
	MaskPaths           []string `json:"mask_paths"`
	RequiredExecOptions []string `json:"required_exec_options"`
}

// Manifest records compiled inputs and binds them to a single launch. It does
// not describe the effective state of a native harness at runtime.
type Manifest struct {
	SchemaVersion       int                 `json:"schema_version"`
	Directory           string              `json:"directory"`
	Launch              contracts.LaunchRef `json:"launch"`
	SubjectRevision     string              `json:"subject_revision"`
	ProfileRevision     int                 `json:"profile_revision"`
	Harness             string              `json:"harness"`
	HarnessPlatform     string              `json:"harness_platform"`
	HarnessVersion      string              `json:"harness_version"`
	HarnessSHA256       string              `json:"harness_sha256"`
	PolicySHA256        string              `json:"policy_sha256"`
	ContextSHA256       string              `json:"context_sha256"`
	Role                string              `json:"role"`
	RoleSource          resolved.Citation   `json:"role_source"`
	WorktreeAccess      string              `json:"worktree_access_intent"`
	ModelRoute          ModelRoute          `json:"model_route"`
	MCPRoute            string              `json:"mcp_route"`
	Capabilities        []Capability        `json:"capabilities"`
	Skills              []Skill             `json:"skills"`
	Inputs              []Input             `json:"inputs"`
	Layout              Layout              `json:"layout"`
	NativeQualification string              `json:"native_qualification"`
	Digest              string              `json:"digest,omitempty"`
}

type Bundle struct {
	manifest Manifest
	files    []file
}

type file struct {
	path    string
	content string
}
