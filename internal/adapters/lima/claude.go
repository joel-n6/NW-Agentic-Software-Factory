package lima

import (
	_ "embed"
	"errors"
	"strconv"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

//go:embed claude.sh
var claudeShell string

//go:embed claude.py
var claudeResponder string

// Legacy runner IDs hash the entire transmitted recipe. Omit the Claude-only
// sections so existing worker configurations can still reconcile their units.
func legacyGuestRecipe(source string) string {
	return omitGuestSections(omitGuestSections(source, "CLAUDE REVIEW"), "CLAUDE FIXTURE")
}

func omitGuestSections(source, label string) string {
	begin := "# BEGIN " + label + "\n"
	end := "# END " + label + "\n"
	var legacy strings.Builder
	for {
		before, marked, found := strings.Cut(source, begin)
		if strings.Contains(before, end) {
			panic("unmatched Claude guest recipe marker")
		}
		legacy.WriteString(before)
		if !found {
			return legacy.String()
		}
		inside, after, closed := strings.Cut(marked, end)
		if !closed || strings.Contains(inside, begin) {
			panic("unmatched Claude guest recipe marker")
		}
		source = after
	}
}

var claudeProgramRecipe = "claude_responder=$(cat <<'FACTORY_CLAUDE_PY'\n" + claudeResponder +
	"FACTORY_CLAUDE_PY\n)\n" + claudeShell + "\n"

var claudeRecipe = claudeProgramRecipe + omitGuestSections(guestSource, "CLAUDE REVIEW")

var claudeFixtureProfileSHA256 = contracts.SHA256([]byte(claudeRecipe))

// ClaudeFixtureProfileSHA256 identifies the synthetic-only Claude Code recipe.
func ClaudeFixtureProfileSHA256() string {
	return claudeFixtureProfileSHA256
}

func claudeGuestRecipe() string {
	return "claude_profile_sha256=" + claudeFixtureProfileSHA256 + "\n" + claudeRecipe
}

func (r Runner) claudeProfile() string {
	if r.ClaudeReviewer {
		return ClaudeReviewerProfileSHA256()
	}
	if r.ClaudeFixture {
		return ClaudeFixtureProfileSHA256()
	}
	return ""
}

func (r Runner) validateClaudeProfile() error {
	if r.ClaudeFixture && r.ClaudeReviewer {
		return contracts.Reject(contracts.CodeInvalid, "select one Claude fixture profile")
	}
	if pin := r.claudeProfile(); pin != "" {
		if r.NativeProfileSHA256 != pin || r.SyntheticGateway || r.ReviewedGateway ||
			r.PublicTaskGateway || r.FundedPublicTaskGateway || r.PublicTaskModel != "" || r.PythonCheck != nil {
			return contracts.Reject(contracts.CodeInvalid, "Claude fixture requires its exact profile and a dedicated credential-free runner")
		}
	} else if r.NativeProfileSHA256 == ClaudeFixtureProfileSHA256() || r.NativeProfileSHA256 == ClaudeReviewerProfileSHA256() {
		return contracts.Reject(contracts.CodeInvalid, "Claude profile requires the explicit Claude fixture selection")
	}
	return nil
}

func claudeReadback(values map[string]string) (*contracts.ClaudeFixtureObservation, error) {
	const (
		prefix   = "claude_result_"
		maxBytes = 1024
	)
	for key, value := range values {
		if strings.HasPrefix(key, prefix) && value == "" {
			return nil, errors.New("guest returned an empty Claude result chunk")
		}
	}
	data, err := decodeWireChunks(values, prefix, 7)
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes {
		return nil, errors.New("guest Claude fixture evidence exceeded its size limit")
	}
	observation := &contracts.ClaudeFixtureObservation{ProfileSHA256: values["profile_sha256"]}
	if len(data) == 0 {
		return observation, nil
	}
	if values["output"] != "captured" || values["stdout_bytes"] != strconv.Itoa(len(data)) ||
		values["stdout_sha256"] != contracts.SHA256(data) {
		return nil, errors.New("guest Claude fixture result did not match captured stdout")
	}
	var result contracts.ClaudeFixtureResult
	if err := jsoninput.Decode(data, &result); err != nil {
		return nil, errors.New("guest returned malformed Claude fixture evidence")
	}
	observation.Result = &result
	return observation, nil
}
