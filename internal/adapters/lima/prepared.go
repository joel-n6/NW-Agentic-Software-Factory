package lima

import (
	"encoding/base64"
	"encoding/json"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	MaxFixtureGitBundle = 16 * 1024
	fixtureBundle       = "dd27d6ecab3d145dd84c4bc4e27d6f6a851efd19a07ae9ee94d27437f7148e8a"
	fixtureConfig       = "bb8a557585b2141402fcbd51b00b27644c2ed38c2224e19aa3141fbd69a86435"
	fixtureSubject      = "1bce7fdb35185a5454b6f4a83fd168768298213c7bec66e0773ffa957268e37d"
)

// PreparedPayload is populated only from the verified compiler snapshot and
// the closed synthetic fixture. It is never stored in a lifecycle receipt.
type PreparedPayload struct {
	Binding   contracts.PreparedProfile `json:"binding"`
	Files     map[string]string         `json:"files"`
	GitBundle []byte                    `json:"git_bundle"`
}

// Validate refuses inputs outside the one trusted diagnostic tuple before
// reserving or dispatching a launch.
func (p *PreparedPayload) Validate(want *contracts.PreparedProfile) error {
	if want == nil || p == nil || *want != p.Binding || want.SubjectRevision != fixtureSubject ||
		len(p.GitBundle) > MaxFixtureGitBundle || contracts.SHA256(p.GitBundle) != fixtureBundle || len(p.Files) != 4 ||
		contracts.SHA256([]byte(p.Files["config.toml"])) != want.ConfigSHA256 || len(p.Files["config.toml"]) > 4096 ||
		want.ConfigSHA256 != fixtureConfig {
		return contracts.Reject(contracts.CodeConflict, "prepared payload does not match the pinned synthetic launch")
	}
	for name, digest := range map[string]string{
		"instructions.md":                "85fbe5328b4ed9f2b8f72984c75fabfbb7a7981ca24c53f5cad74537a2f29703",
		"skills/factory-review/SKILL.md": "89ed108dec57d6a17fe1b386380a22708707f4ea45f9d491bc46d4a3e718eb2d",
		"skills/project-review/SKILL.md": "86ac225c3e49214cec707126919ce51d4eb80043710710930f14b5630229468f",
	} {
		if contracts.SHA256([]byte(p.Files[name])) != digest {
			return contracts.Reject(contracts.CodeConflict, "prepared role or skills differ from the pinned synthetic bytes")
		}
	}
	return nil
}

func preparedInput(want *contracts.PreparedProfile, p *PreparedPayload) (string, error) {
	if err := p.Validate(want); err != nil {
		return "", err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	// Only this bounded base64 string is added to the existing stdin recipe.
	// It is never interpreted as shell source or passed through remote argv.
	return "prepared_payload=" + base64.StdEncoding.EncodeToString(data) + "\n", nil
}
