package contracts

import "testing"

func claudeReviewRequest() LaunchRequest {
	r := claudeFixtureRequest()
	r.Kind = KindClaudeReviewer
	r.Prepared = &PreparedProfile{
		ManifestSHA256: SHA256([]byte("review manifest")), SubjectRevision: "review-subject",
		ConfigSHA256: SHA256([]byte("{}\n")),
	}
	r.ClaudeReview = &ClaudeReviewBinding{
		RoleSHA256: SHA256([]byte("review instructions")),
		Factory:    ClaudeReviewSkill{Alias: "factory-review", BodySHA256: SHA256([]byte("factory body"))},
		Project:    ClaudeReviewSkill{Alias: "project-review", BodySHA256: SHA256([]byte("project body"))},
	}
	return r
}

func TestClaudeReviewBindsPreparedRoleAndTwoScopes(t *testing.T) {
	r := claudeReviewRequest()
	if err := r.Validate(); err != nil || IsNativeKind(r.Kind) || IsProposalKind(r.Kind) {
		t.Fatalf("offline reviewer carries managed authority or rejected valid scope: %v", err)
	}
	for name, change := range map[string]func(*LaunchRequest){
		"manifest absent":       func(r *LaunchRequest) { r.Prepared = nil },
		"manifest hash absent":  func(r *LaunchRequest) { r.Prepared.ManifestSHA256 = "" },
		"subject absent":        func(r *LaunchRequest) { r.Prepared.SubjectRevision = "" },
		"config absent":         func(r *LaunchRequest) { r.Prepared.ConfigSHA256 = "" },
		"profile pin absent":    func(r *LaunchRequest) { r.ProfileSHA256 = "" },
		"review binding absent": func(r *LaunchRequest) { r.ClaudeReview = nil },
		"role absent":           func(r *LaunchRequest) { r.ClaudeReview.RoleSHA256 = "" },
		"factory impersonated":  func(r *LaunchRequest) { r.ClaudeReview.Factory = r.ClaudeReview.Project },
		"bad project alias":     func(r *LaunchRequest) { r.ClaudeReview.Project.Alias = "project-review/other" },
		"project body absent":   func(r *LaunchRequest) { r.ClaudeReview.Project.BodySHA256 = "" },
		"managed policy":        func(r *LaunchRequest) { r.PolicySHA256 = SHA256([]byte("policy")) },
		"public task":           func(r *LaunchRequest) { r.PublicTask = &PublicTaskInput{} },
		"candidate edit":        func(r *LaunchRequest) { r.Candidate = &CandidateBinding{} },
		"verifier":              func(r *LaunchRequest) { r.Verification = &CandidateCheck{} },
		"short output":          func(r *LaunchRequest) { r.OutputLimit = ClaudeSmokeMinOutput - 1 },
	} {
		t.Run(name, func(t *testing.T) {
			changed := claudeReviewRequest()
			change(&changed)
			if changed.Validate() == nil {
				t.Fatal("unapproved reviewer launch input accepted")
			}
		})
	}
	for _, kind := range []string{KindClaudeSmoke, KindCodexSmoke, KindFixture} {
		t.Run(kind, func(t *testing.T) {
			changed := claudeFixtureRequest()
			changed.Kind, changed.ClaudeReview = kind, r.ClaudeReview
			if kind == KindFixture {
				changed.ProfileSHA256 = ""
			}
			if changed.Validate() == nil {
				t.Fatal("another launch kind accepted reviewer inputs")
			}
		})
	}
}

func claudeReviewExit(in LaunchInvocation) RunnerObservation {
	o := claudeFixtureExit(in)
	zero, two, plugins, inputTokens, outputTokens := 0, 2, 3, 22, 8
	binding := in.Request.ClaudeReview
	o.Claude.Result = nil
	o.Claude.Review = &ClaudeReviewResult{
		ManifestSHA256: in.Request.Prepared.ManifestSHA256, RoleSHA256: binding.RoleSHA256,
		Model: ClaudeSmokeModel, Protocol: ClaudeSmokeProtocol,
		HarnessVersion: ClaudeSmokeVersion, HarnessSHA256: ClaudeSmokeSHA256,
		ToolCount: &zero, MCPServerCount: &zero, SkillCount: &two, BuiltinPluginCount: &plugins,
		RequestCount: 2, MaxOutputTokens: 256, Turns: []ClaudeReviewSkill{binding.Factory, binding.Project},
		Usage: &ClaudeFixtureUsage{InputTokens: &inputTokens, OutputTokens: &outputTokens},
	}
	return o
}

func TestClaudeReviewRequiresMatchingMeasuredTurnsAndFencedCleanup(t *testing.T) {
	r := claudeReviewRequest()
	in, err := r.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	if err := claudeReviewExit(in).Validate(in); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*RunnerObservation){
		"missing review": func(o *RunnerObservation) { o.Claude.Review = nil },
		"wrong profile":  func(o *RunnerObservation) { o.Claude.ProfileSHA256 = SHA256([]byte("other")) },
		"wrong manifest": func(o *RunnerObservation) { o.Claude.Review.ManifestSHA256 = SHA256([]byte("other")) },
		"wrong role":     func(o *RunnerObservation) { o.Claude.Review.RoleSHA256 = SHA256([]byte("other")) },
		"wrong version":  func(o *RunnerObservation) { o.Claude.Review.HarnessVersion = CodexSmokeVersion },
		"wrong model":    func(o *RunnerObservation) { o.Claude.Review.Model = CodexSmokeModel },
		"wrong protocol": func(o *RunnerObservation) { o.Claude.Review.Protocol = "openai-responses" },
		"wrong binary":   func(o *RunnerObservation) { o.Claude.Review.HarnessSHA256 = CodexSmokeSHA256 },
		"wrong alias":    func(o *RunnerObservation) { o.Claude.Review.Turns[0].Alias = "factory-different" },
		"wrong body":     func(o *RunnerObservation) { o.Claude.Review.Turns[1].BodySHA256 = SHA256([]byte("other")) },
		"out of order": func(o *RunnerObservation) {
			o.Claude.Review.Turns[1], o.Claude.Review.Turns[0] = o.Claude.Review.Turns[0], o.Claude.Review.Turns[1]
		},
		"partial turns":   func(o *RunnerObservation) { o.Claude.Review.Turns = o.Claude.Review.Turns[:1] },
		"ambiguous tools": func(o *RunnerObservation) { o.Claude.Review.ToolCount = nil },
		"enabled MCP": func(o *RunnerObservation) {
			one := 1
			o.Claude.Review.MCPServerCount = &one
		},
		"extra skill":                  func(o *RunnerObservation) { *o.Claude.Review.SkillCount = 3 },
		"extra request":                func(o *RunnerObservation) { o.Claude.Review.RequestCount = 3 },
		"unsupported plugin inventory": func(o *RunnerObservation) { *o.Claude.Review.BuiltinPluginCount = 4 },
		"partial usage":                func(o *RunnerObservation) { o.Claude.Review.Usage.InputTokens = nil },
		"wrong aggregate usage":        func(o *RunnerObservation) { *o.Claude.Review.Usage.OutputTokens = 7 },
		"unbounded tokens":             func(o *RunnerObservation) { o.Claude.Review.MaxOutputTokens++ },
		"incomplete fence":             func(o *RunnerObservation) { o.StopProof.StartFenced = false },
		"foreign smoke":                func(o *RunnerObservation) { o.Claude.Result = claudeFixtureExit(in).Claude.Result },
		"foreign native":               func(o *RunnerObservation) { o.Native = &NativeObservation{} },
	} {
		t.Run(name, func(t *testing.T) {
			o := claudeReviewExit(in)
			change(&o)
			if o.Validate(in) == nil {
				t.Fatal("unverified scoped reviewer result accepted")
			}
		})
	}
	unknownReadback := claudeReviewExit(in)
	unknownReadback.Claude.Review.Usage, unknownReadback.Claude.Review.BuiltinPluginCount = nil, nil
	if err := unknownReadback.Validate(in); err != nil {
		t.Fatalf("explicit unknown usage or plugins refused: %v", err)
	}
	for _, state := range []string{LaunchStopped, LaunchUnknown} {
		o := claudeReviewExit(in)
		o.State, o.ExitCode, o.Claude.Review = state, nil, nil
		if state == LaunchUnknown {
			o.StopProof = nil
			o.Claude = nil
		}
		if err := o.Validate(in); err != nil {
			t.Fatalf("reviewer terminal state %s refused without result: %v", state, err)
		}
	}

	smoke, err := claudeFixtureRequest().Invocation()
	if err != nil {
		t.Fatal(err)
	}
	o := claudeFixtureExit(smoke)
	o.Claude.Review = claudeReviewExit(in).Claude.Review
	if o.Validate(smoke) == nil {
		t.Fatal("legacy smoke accepted reviewer evidence")
	}
}

func TestClaudeReviewAliasesUseEnrolledNameSyntax(t *testing.T) {
	r := claudeReviewRequest()
	r.ClaudeReview.Factory.Alias = "factory-change--discipline"
	if err := r.Validate(); err != nil {
		t.Fatalf("valid enrolled skill alias refused: %v", err)
	}
	for _, alias := range []string{"factory--leading", "factory-trailing-", "factory-review--", "project-review"} {
		r.ClaudeReview.Factory.Alias = alias
		if r.Validate() == nil {
			t.Fatalf("invalid alias accepted: %q", alias)
		}
	}
}
