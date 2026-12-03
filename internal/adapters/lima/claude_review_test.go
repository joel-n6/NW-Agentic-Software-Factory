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

func claudeReviewLaunch(t *testing.T) (contracts.LaunchInvocation, *PreparedClaudeReviewer) {
	t.Helper()
	request := claudeFixtureLaunch(t).Request
	request.Kind = contracts.KindClaudeReviewer
	request.ProfileSHA256 = ClaudeReviewerProfileSHA256()
	settings, role, factory, project := "{}\n", "Read only.", "Factory guidance", "Project guidance"
	binding := contracts.ClaudeReviewBinding{RoleSHA256: contracts.SHA256([]byte(role)),
		Factory: contracts.ClaudeReviewSkill{Alias: "factory-check", BodySHA256: contracts.SHA256([]byte(factory))},
		Project: contracts.ClaudeReviewSkill{Alias: "project-check", BodySHA256: contracts.SHA256([]byte(project))},
	}
	files := map[string]string{"settings.json": settings, "instructions.md": role,
		"skills/factory-check/SKILL.md": factory, "skills/project-check/SKILL.md": project}
	var inputs []map[string]any
	for path, content := range files {
		inputs = append(inputs, map[string]any{"path": path, "sha256": contracts.SHA256([]byte(content)), "bytes": len(content)})
	}
	revision := strings.Repeat("f", 40)
	data, err := json.Marshal(map[string]any{"launch": request.Ref, "subject_revision": revision, "inputs": inputs})
	if err != nil {
		t.Fatal(err)
	}
	request.Prepared = &contracts.PreparedProfile{ManifestSHA256: contracts.SHA256(data), SubjectRevision: revision, ConfigSHA256: contracts.SHA256([]byte(settings))}
	request.ClaudeReview = &binding
	launch, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	return launch, &PreparedClaudeReviewer{ManifestJSON: string(data), Binding: binding, Files: files}
}

func TestClaudeReviewerSelectionAndInputs(t *testing.T) {
	launch, payload := claudeReviewLaunch(t)
	pin := ClaudeReviewerProfileSHA256()
	if pin == ClaudeFixtureProfileSHA256() || pin == NativeProfileSHA256() ||
		!strings.HasPrefix(claudeReviewerGuestRecipe(), "claude_review_profile_sha256="+pin+"\n") {
		t.Fatal("reviewer recipe did not receive its own profile")
	}
	reviewer := Runner{ClaudeReviewer: true, NativeProfileSHA256: pin}
	if err := reviewer.ValidateLaunchTransport(launch.Request); err != nil {
		t.Fatal(err)
	}
	if reviewer.ValidateLaunchTransport(claudeFixtureLaunch(t).Request) == nil ||
		(Runner{ClaudeFixture: true, NativeProfileSHA256: ClaudeFixtureProfileSHA256()}).ValidateLaunchTransport(launch.Request) == nil ||
		(Runner{NativeProfileSHA256: pin}).ValidateLaunchTransport(launch.Request) == nil {
		t.Fatal("reviewer and existing modes can select each other")
	}
	input, err := payload.input(launch.Request)
	if err != nil || !strings.HasPrefix(input, "claude_review_payload=") || strings.Count(input, "\n") != 1 || strings.Contains(input, "Factory guidance") {
		t.Fatalf("verified profile was not carried as one opaque shell-safe assignment: %v", err)
	}
	for name, mutate := range map[string]func(*PreparedClaudeReviewer){
		"changed role":       func(p *PreparedClaudeReviewer) { p.Files["instructions.md"] += "Tampered" },
		"changed skill":      func(p *PreparedClaudeReviewer) { p.Files["skills/factory-check/SKILL.md"] += "Tampered" },
		"unexpected file":    func(p *PreparedClaudeReviewer) { p.Files["different"] = "unexpected" },
		"foreign alias":      func(p *PreparedClaudeReviewer) { p.Binding.Factory.Alias = "factory-unapproved" },
		"different manifest": func(p *PreparedClaudeReviewer) { p.ManifestJSON += "\n" },
	} {
		t.Run(name, func(t *testing.T) {
			launch, payload := claudeReviewLaunch(t)
			mutate(payload)
			if err := payload.Validate(launch.Request); err == nil {
				t.Fatal("accepted changed reviewer snapshot")
			}
		})
	}
}

func TestClaudeReviewerReadbackRequiresOrderedBoundTurns(t *testing.T) {
	launch, _ := claudeReviewLaunch(t)
	zero, two := 0, 2
	for name, mutate := range map[string]func(*contracts.ClaudeReviewResult, map[string]string){
		"verified": func(_ *contracts.ClaudeReviewResult, _ map[string]string) {},
		"wrong order": func(result *contracts.ClaudeReviewResult, _ map[string]string) {
			result.Turns[0], result.Turns[1] = result.Turns[1], result.Turns[0]
		},
		"foreign role": func(result *contracts.ClaudeReviewResult, _ map[string]string) {
			result.RoleSHA256 = result.ManifestSHA256
		},
		"foreign profile": func(_ *contracts.ClaudeReviewResult, values map[string]string) {
			values["profile_sha256"] = ClaudeFixtureProfileSHA256()
		},
		"missing process proof": func(_ *contracts.ClaudeReviewResult, values map[string]string) {
			delete(values, "start_fenced")
		},
		"truncated": func(_ *contracts.ClaudeReviewResult, values map[string]string) {
			values["truncated"] = "true"
		},
	} {
		t.Run(name, func(t *testing.T) {
			binding := launch.Request.ClaudeReview
			result := contracts.ClaudeReviewResult{ManifestSHA256: launch.Request.Prepared.ManifestSHA256,
				RoleSHA256: binding.RoleSHA256, Model: contracts.ClaudeSmokeModel, Protocol: contracts.ClaudeSmokeProtocol,
				HarnessVersion: contracts.ClaudeSmokeVersion, HarnessSHA256: contracts.ClaudeSmokeSHA256,
				ToolCount: &zero, MCPServerCount: &zero, SkillCount: &two, RequestCount: 2, MaxOutputTokens: 256,
				Turns: []contracts.ClaudeReviewSkill{binding.Factory, binding.Project},
			}
			values := exitResponse(launch)
			values["exit_code"], values["truncated"] = "0", "false"
			values["profile_sha256"] = launch.Request.ProfileSHA256
			mutate(&result, values)
			data, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			values["stdout_bytes"], values["stdout_sha256"] = strconv.Itoa(len(data)), contracts.SHA256(data)
			encoded := base64.StdEncoding.EncodeToString(data)
			for offset := 0; offset < len(encoded); offset += 200 {
				values["claude_review_"+strconv.Itoa(offset/200)] = encoded[offset:min(offset+200, len(encoded))]
			}
			got, err := observation(launch, values, time.Now().UTC())
			if name == "verified" {
				if err != nil || got.Claude == nil || got.Claude.Review == nil || got.Claude.Result != nil || got.Native != nil {
					t.Fatalf("valid review receipt was rejected or lost: %+v, %v", got, err)
				}
			} else if err == nil {
				t.Fatal("accepted invalid reviewer receipt")
			}
		})
	}
}
