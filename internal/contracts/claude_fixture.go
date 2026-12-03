package contracts

const (
	KindClaudeSmoke      = "claude-smoke-offline"
	KindClaudeReviewer   = "claude-review-offline"
	ClaudeSmokeModel     = "claude-sonnet-4-6"
	ClaudeSmokeProtocol  = "anthropic-messages"
	ClaudeSmokeVersion   = "2.1.332"
	ClaudeSmokeMinOutput = 1024
	ClaudeSmokeSHA256    = "50c305fcb8912851ce774429131d94ed6f84edbe3d8d0ed7a59dade5d893acc0"

	claudeFixtureAnswer = "fixture-answer"
)

// ClaudeFixtureObservation binds offline evidence to the selected profile. The
// harness and loopback responder share the supervised unit and its stop proof.
type ClaudeFixtureObservation struct {
	ProfileSHA256 string               `json:"profile_sha256"`
	Result        *ClaudeFixtureResult `json:"result,omitempty"`
	Review        *ClaudeReviewResult  `json:"review,omitempty"`
}

// ClaudeFixtureResult records only measured points from the local synthetic
// turn. Nil usage reports that token counts were unavailable.
type ClaudeFixtureResult struct {
	ArtifactSHA256     string              `json:"artifact_sha256"`
	Model              string              `json:"model"`
	Protocol           string              `json:"protocol"`
	HarnessVersion     string              `json:"harness_version"`
	HarnessSHA256      string              `json:"harness_sha256"`
	ToolCount          *int                `json:"tool_count"`
	MCPServerCount     *int                `json:"mcp_server_count"`
	SkillCount         *int                `json:"skill_count"`
	BuiltinPluginCount int                 `json:"builtin_plugin_count"`
	RequestCount       int                 `json:"request_count"`
	MaxOutputTokens    int                 `json:"max_output_tokens"`
	Usage              *ClaudeFixtureUsage `json:"usage"`
}

// ClaudeFixtureUsage counts tokens supplied by the synthetic responder.
type ClaudeFixtureUsage struct {
	InputTokens  *int `json:"input_tokens"`
	OutputTokens *int `json:"output_tokens"`
}

func (o RunnerObservation) validateClaude(in LaunchInvocation) error {
	c := o.Claude
	if in.Request.Kind != KindClaudeSmoke && in.Request.Kind != KindClaudeReviewer {
		if c != nil {
			return Reject(CodeConflict, "Claude fixture evidence belongs to a different launch kind")
		}
		return nil
	}
	if c == nil && o.State == LaunchUnknown {
		return nil
	}
	if c == nil || c.ProfileSHA256 != in.Request.ProfileSHA256 {
		return Reject(CodeConflict, "Claude fixture evidence does not match the selected profile")
	}
	completed := o.State == LaunchExited && o.ExitCode != nil && *o.ExitCode == 0 && o.StopProof.Complete()
	if in.Request.Kind == KindClaudeReviewer {
		if completed && c.Review == nil {
			return Reject(CodeUnknown, "Claude reviewer exited successfully without a verified result")
		}
		if c.Result != nil || (c.Review != nil && (!completed || !c.Review.valid(in.Request))) {
			return Reject(CodeConflict, "Claude reviewer evidence does not match the prepared role and ordered scoped turns")
		}
		return nil
	}
	if c.Review != nil {
		return Reject(CodeConflict, "Claude reviewer evidence belongs to a different launch kind")
	}
	if completed && c.Result == nil {
		return Reject(CodeUnknown, "Claude fixture exited successfully without a verified result")
	}
	if c.Result != nil && (!completed || !c.Result.valid()) {
		return Reject(CodeConflict, "Claude fixture result does not match the measured synthetic turn")
	}
	return nil
}

func (r ClaudeFixtureResult) valid() bool {
	return r.ArtifactSHA256 == SHA256([]byte(claudeFixtureAnswer)) &&
		r.Model == ClaudeSmokeModel && r.Protocol == ClaudeSmokeProtocol &&
		r.HarnessVersion == ClaudeSmokeVersion && r.HarnessSHA256 == ClaudeSmokeSHA256 &&
		isCount(r.ToolCount, 0) && isCount(r.MCPServerCount, 0) && isCount(r.SkillCount, 0) &&
		r.BuiltinPluginCount == 3 && r.RequestCount == 1 && r.MaxOutputTokens == 256 &&
		(r.Usage == nil || (isCount(r.Usage.InputTokens, 11) && isCount(r.Usage.OutputTokens, 4)))
}

func isCount(value *int, expected int) bool {
	return value != nil && *value == expected
}
