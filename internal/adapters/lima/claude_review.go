package lima

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

//go:embed claude_review.sh
var claudeReviewShell string

//go:embed claude_review.py
var claudeReviewResponder string

var claudeReviewRecipe = claudeProgramRecipe + "claude_review_responder=$(cat <<'FACTORY_CLAUDE_REVIEW_PY'\n" +
	claudeReviewResponder + "FACTORY_CLAUDE_REVIEW_PY\n)\n" + claudeReviewShell + "\n" + omitGuestSections(guestSource, "CLAUDE FIXTURE")

var claudeReviewerProfileSHA256 = contracts.SHA256([]byte(claudeReviewRecipe))
var claudeReviewRevision = regexp.MustCompile(`^[0-9a-f]{1,128}$`)

// Keep transport bounds aligned with guest staging.
const (
	maxClaudeReviewPayload = 96 * 1024 // encoded bytes
	maxClaudeReviewFile    = 16 * 1024
)

// ClaudeReviewerProfileSHA256 identifies the separate, synthetic reviewer recipe.
func ClaudeReviewerProfileSHA256() string { return claudeReviewerProfileSHA256 }

func claudeReviewerGuestRecipe() string {
	return "claude_review_profile_sha256=" + claudeReviewerProfileSHA256 + "\n" + claudeReviewRecipe
}

// PreparedClaudeReviewer carries the reviewed compiler snapshot. It is only
// provided on a fresh start. Observe and stop use the journalled launch binding.
type PreparedClaudeReviewer struct {
	ManifestJSON string
	Binding      contracts.ClaudeReviewBinding
	Files        map[string]string
}

func (p *PreparedClaudeReviewer) Validate(request contracts.LaunchRequest) error {
	_, err := p.input(request)
	return err
}

func (p *PreparedClaudeReviewer) input(request contracts.LaunchRequest) (string, error) {
	if p == nil || request.Kind != contracts.KindClaudeReviewer || request.Prepared == nil || request.ClaudeReview == nil {
		return "", contracts.Reject(contracts.CodeInvalid, "fresh Claude review requires its verified prepared profile")
	}
	prepared := request.Prepared
	review := p.Binding
	var manifest struct {
		Launch          contracts.LaunchRef `json:"launch"`
		SubjectRevision string              `json:"subject_revision"`
		Inputs          []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
			Bytes  int    `json:"bytes"`
		} `json:"inputs"`
	}
	if review != *request.ClaudeReview || !claudeReviewRevision.MatchString(prepared.SubjectRevision) ||
		len(p.ManifestJSON) > maxClaudeReviewPayload || contracts.SHA256([]byte(p.ManifestJSON)) != prepared.ManifestSHA256 ||
		json.Unmarshal([]byte(p.ManifestJSON), &manifest) != nil || manifest.Launch != request.Ref ||
		manifest.SubjectRevision != prepared.SubjectRevision {
		return "", contracts.Reject(contracts.CodeConflict, "prepared Claude manifest differs from the reviewed launch binding")
	}
	settings := p.Files["settings.json"]
	if len(p.Files) != 4 || len(manifest.Inputs) != len(p.Files) || settings != "{}\n" ||
		contracts.SHA256([]byte(settings)) != prepared.ConfigSHA256 ||
		contracts.SHA256([]byte(p.Files["instructions.md"])) != review.RoleSHA256 {
		return "", contracts.Reject(contracts.CodeConflict, "prepared Claude settings or role differ from their reviewed binding")
	}
	paths := map[string]bool{
		"settings.json": true, "instructions.md": true,
		"skills/" + review.Factory.Alias + "/SKILL.md": true,
		"skills/" + review.Project.Alias + "/SKILL.md": true,
	}
	for _, input := range manifest.Inputs {
		content, ok := p.Files[input.Path]
		if !ok || !paths[input.Path] || len(content) != input.Bytes || contracts.SHA256([]byte(content)) != input.SHA256 {
			return "", contracts.Reject(contracts.CodeConflict, "prepared Claude input differs from its reviewed content")
		}
		if len(content) == 0 || len(content) > maxClaudeReviewFile {
			return "", contracts.Reject(contracts.CodeInvalid, "prepared Claude input exceeds its file bounds")
		}
		delete(paths, input.Path)
	}
	payload, err := json.Marshal(struct {
		Binding      *contracts.PreparedProfile    `json:"binding"`
		Review       contracts.ClaudeReviewBinding `json:"review"`
		ManifestJSON string                        `json:"manifest_json"`
		Files        map[string]string             `json:"files"`
	}{prepared, review, p.ManifestJSON, p.Files})
	if err != nil || base64.StdEncoding.EncodedLen(len(payload)) > maxClaudeReviewPayload {
		return "", contracts.Reject(contracts.CodeInvalid, "prepared Claude review exceeds its transfer limit")
	}
	return "claude_review_payload=" + base64.StdEncoding.EncodeToString(payload) + "\n", nil
}

func claudeReviewerReadback(values map[string]string) (*contracts.ClaudeFixtureObservation, error) {
	const prefix = "claude_review_"
	for key, value := range values {
		if strings.HasPrefix(key, prefix) && value == "" {
			return nil, errors.New("guest returned an empty Claude review chunk")
		}
	}
	data, err := decodeWireChunks(values, prefix, 28)
	if err != nil {
		return nil, err
	}
	if len(data) > 4096 {
		return nil, errors.New("guest Claude review evidence exceeded its size limit")
	}
	observation := &contracts.ClaudeFixtureObservation{ProfileSHA256: values["profile_sha256"]}
	if len(data) == 0 {
		return observation, nil
	}
	if values["output"] != "captured" || values["truncated"] != "false" ||
		values["stdout_bytes"] != strconv.Itoa(len(data)) || values["stdout_sha256"] != contracts.SHA256(data) {
		return nil, errors.New("guest Claude review did not match captured stdout")
	}
	var result contracts.ClaudeReviewResult
	if err := jsoninput.Decode(data, &result); err != nil {
		return nil, errors.New("guest returned malformed Claude review evidence")
	}
	observation.Review = &result
	return observation, nil
}
