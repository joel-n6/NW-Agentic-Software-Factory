package lima

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestClaudeRecipePreservesExistingRunnerIdentity(t *testing.T) {
	const (
		originalGuestDigest   = "b0b6efea43d3437f07b135f4c3bfd242c7e79fa12800b47e69b9889ec19e8db4"
		originalClaudeProfile = "fea3061b7c0bebc8d8c725aac86e924097218865e93f917ce7ecd90097dfeebc"
		originalClaudeGuest   = "6fd8682b9943fe4bfc08dd9cb0b98f147c0633d4e39487c891425e96f8aaaf3f"
	)
	if got := contracts.SHA256([]byte(guestRecipe)); got != originalGuestDigest {
		t.Fatalf("legacy guest recipe changed; old runner IDs would no longer resolve: %s", got)
	}
	pin := ClaudeFixtureProfileSHA256()
	rendered := claudeGuestRecipe()
	if pin != originalClaudeProfile || contracts.SHA256([]byte(rendered)) != originalClaudeGuest || pin == NativeProfileSHA256() ||
		!strings.HasPrefix(rendered, "claude_profile_sha256="+pin+"\n") ||
		!strings.Contains(rendered, "claude_prepared()") {
		t.Fatal("Claude fixture recipe did not receive its own profile")
	}
	identity := Identity{ClaudeVersion: contracts.ClaudeSmokeVersion, NativeProfileSHA256: pin}
	if identity.ExpectedNativeProfileSHA256() == identity.NativeProfileSHA256 {
		t.Fatal("Claude identity satisfied the managed Codex profile check")
	}
}

func TestClaudeSelectionCannotUseOtherLaunchRoutes(t *testing.T) {
	root := t.TempDir()
	cfg := WorkerConfig{SchemaVersion: contracts.Version, StateRoot: root + "/journal", LimaHome: root + "/lima",
		LimaPath: root + "/limactl", Instance: "factory-f03", ClaudeFixture: true, NativeProfileSHA256: ClaudeFixtureProfileSHA256()}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("exact Claude fixture config rejected: %v", err)
	}
	for name, mutate := range map[string]func(*WorkerConfig){
		"missing selection": func(c *WorkerConfig) { c.ClaudeFixture = false },
		"missing profile":   func(c *WorkerConfig) { c.NativeProfileSHA256 = "" },
		"Codex profile":     func(c *WorkerConfig) { c.NativeProfileSHA256 = NativeProfileSHA256() },
		"synthetic relay":   func(c *WorkerConfig) { c.SyntheticGateway = true },
		"reviewed relay":    func(c *WorkerConfig) { c.ReviewedGateway = true },
		"public task relay": func(c *WorkerConfig) { c.PublicTaskGateway = true },
		"Python CLI check":  func(c *WorkerConfig) { c.PythonCheck = &contracts.PythonCLICheck{} },
	} {
		t.Run(name, func(t *testing.T) {
			bad := cfg
			mutate(&bad)
			if err := bad.Validate(); err == nil {
				t.Fatal("accepted incompatible operator selection")
			}
		})
	}
	request := claudeFixtureLaunch(t).Request
	if err := cfg.Runner().ValidateLaunchTransport(request); err != nil {
		t.Fatalf("exact Claude fixture launch rejected: %v", err)
	}
	if err := (Runner{}).ValidateLaunchTransport(request); err == nil {
		t.Fatal("deterministic runner accepted Claude launch")
	}
	if err := cfg.Runner().ValidateLaunchTransport(launchFixture(t).Request); err == nil {
		t.Fatal("Claude runner accepted deterministic launch")
	}
	request.ProfileSHA256 = NativeProfileSHA256()
	if err := cfg.Runner().ValidateLaunchTransport(request); err == nil {
		t.Fatal("Claude runner accepted Codex profile")
	}
}

func claudeFixtureLaunch(t *testing.T) contracts.LaunchInvocation {
	t.Helper()
	request := launchFixture(t).Request
	request.Kind = contracts.KindClaudeSmoke
	request.ProfileSHA256 = ClaudeFixtureProfileSHA256()
	request.OutputLimit = contracts.ClaudeSmokeMinOutput
	launch, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	return launch
}

func TestClaudeReadbackVerifiesFencedSyntheticResult(t *testing.T) {
	launch := claudeFixtureLaunch(t)
	zero := 0
	result := contracts.ClaudeFixtureResult{ArtifactSHA256: contracts.SHA256([]byte("fixture-answer")),
		Model: contracts.ClaudeSmokeModel, Protocol: contracts.ClaudeSmokeProtocol,
		HarnessVersion: contracts.ClaudeSmokeVersion, HarnessSHA256: contracts.ClaudeSmokeSHA256,
		ToolCount: &zero, MCPServerCount: &zero, SkillCount: &zero, BuiltinPluginCount: 3, RequestCount: 1, MaxOutputTokens: 256}
	for name, mutate := range map[string]func(map[string]string){
		"verified":            func(values map[string]string) {},
		"foreign profile":     func(values map[string]string) { values["profile_sha256"] = NativeProfileSHA256() },
		"missing first chunk": func(values map[string]string) { delete(values, "claude_result_0") },
		"empty chunk":         func(values map[string]string) { values["claude_result_0"] = "" },
		"bad base64":          func(values map[string]string) { values["claude_result_0"] = "!" },
		"wrong output hash":   func(values map[string]string) { values["stdout_sha256"] = contracts.SHA256([]byte("unrelated")) },
		"missing stop proof":  func(values map[string]string) { delete(values, "start_fenced") },
		"failed process":      func(values map[string]string) { values["exit_code"] = "1" },
	} {
		t.Run(name, func(t *testing.T) {
			values := exitResponse(launch)
			values["exit_code"] = "0"
			values["profile_sha256"] = launch.Request.ProfileSHA256
			data, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			values["stdout_bytes"] = strconv.Itoa(len(data))
			values["stdout_sha256"] = contracts.SHA256(data)
			encoded := base64.StdEncoding.EncodeToString(data)
			for offset := 0; offset < len(encoded); offset += 200 {
				values["claude_result_"+strconv.Itoa(offset/200)] = encoded[offset:min(offset+200, len(encoded))]
			}
			mutate(values)
			got, err := observation(launch, values, time.Now().UTC())
			if name == "verified" {
				if err != nil || got.Claude == nil || got.Claude.Result == nil || got.Claude.Result.Usage != nil || got.Native != nil {
					t.Fatalf("valid receipt was rejected or lost: %+v, %v", got, err)
				}
			} else if err == nil {
				t.Fatal("accepted invalid Claude receipt")
			}
		})
	}
}
