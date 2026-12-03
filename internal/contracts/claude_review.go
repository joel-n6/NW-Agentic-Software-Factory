package contracts

import "strings"

// ClaudeReviewBinding binds the reviewed role and the two ordered native skill
// invocations to a separately pinned PreparedProfile. It grants no tool access.
type ClaudeReviewBinding struct {
	RoleSHA256 string            `json:"role_sha256"`
	Factory    ClaudeReviewSkill `json:"factory"`
	Project    ClaudeReviewSkill `json:"project"`
}

type ClaudeReviewSkill struct {
	Alias      string `json:"alias"`
	BodySHA256 string `json:"body_sha256"`
}

func (b ClaudeReviewBinding) Validate() error {
	if !IsDigest(b.RoleSHA256) || !b.Factory.valid("factory-") || !b.Project.valid("project-") {
		return Reject(CodeInvalid, "Claude reviewer requires one factory and one project skill with exact alias and body digests")
	}
	return nil
}

func (s ClaudeReviewSkill) valid(prefix string) bool {
	name, ok := strings.CutPrefix(s.Alias, prefix)
	return ok && len(s.Alias) <= 64 && IsSlug(name) && IsDigest(s.BodySHA256)
}

// ClaudeReviewResult records the two synthetic Messages turns from a bare,
// offline reviewer loop. SkillCount and Turns count observed invocations. Nil
// Usage or BuiltinPluginCount leaves the corresponding native readback unknown.
type ClaudeReviewResult struct {
	ManifestSHA256     string              `json:"manifest_sha256"`
	RoleSHA256         string              `json:"role_sha256"`
	Model              string              `json:"model"`
	Protocol           string              `json:"protocol"`
	HarnessVersion     string              `json:"harness_version"`
	HarnessSHA256      string              `json:"harness_sha256"`
	ToolCount          *int                `json:"tool_count"`
	MCPServerCount     *int                `json:"mcp_server_count"`
	SkillCount         *int                `json:"skill_count"`
	BuiltinPluginCount *int                `json:"builtin_plugin_count"`
	RequestCount       int                 `json:"request_count"`
	MaxOutputTokens    int                 `json:"max_output_tokens"`
	Turns              []ClaudeReviewSkill `json:"turns"`
	Usage              *ClaudeFixtureUsage `json:"usage"`
}

func (r ClaudeReviewResult) valid(req LaunchRequest) bool {
	return req.Prepared != nil && req.ClaudeReview != nil && r.ManifestSHA256 == req.Prepared.ManifestSHA256 &&
		r.RoleSHA256 == req.ClaudeReview.RoleSHA256 && r.Model == ClaudeSmokeModel &&
		r.Protocol == ClaudeSmokeProtocol && r.HarnessVersion == ClaudeSmokeVersion && r.HarnessSHA256 == ClaudeSmokeSHA256 &&
		isCount(r.ToolCount, 0) && isCount(r.MCPServerCount, 0) && isCount(r.SkillCount, 2) &&
		r.RequestCount == 2 && r.MaxOutputTokens == 256 && len(r.Turns) == 2 &&
		r.Turns[0] == req.ClaudeReview.Factory && r.Turns[1] == req.ClaudeReview.Project &&
		(r.BuiltinPluginCount == nil || isCount(r.BuiltinPluginCount, 3)) &&
		(r.Usage == nil || (isCount(r.Usage.InputTokens, 22) && isCount(r.Usage.OutputTokens, 8)))
}
