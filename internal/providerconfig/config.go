// Package providerconfig stores local operator settings.
// Credentials stay with the selected route's credential custodian.
package providerconfig

import (
	"errors"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	SyntheticRoute = "openai-codex-synthetic"
	BrokerRoute    = "openai-codex-funded-broker"
	BrokerKeyRef   = "macos-broker:openai"
	maxEntries     = 64
)

var (
	ErrInvalid  = errors.New("invalid provider settings")
	ErrConflict = errors.New("provider settings revision changed")
	ErrDenied   = errors.New("provider connection is unavailable for this repository")
)

// Route is derived by the factory rather than accepting caller-provided URLs,
// authentication modes, or model names.
type Route struct {
	ID             string `json:"id"`
	Provider       string `json:"provider"`
	Harness        string `json:"harness"`
	Model          string `json:"model"`
	Transport      string `json:"transport"`
	Authentication string `json:"authentication"`
	Qualification  string `json:"qualification"`
	CredentialRef  string `json:"credential_ref,omitempty"`
}

func Routes() []Route {
	return []Route{
		{SyntheticRoute, "OpenAI-compatible fixture", "Codex", contracts.CodexSmokeModel, "isolated fixture", "none", "synthetic", ""},
		{BrokerRoute, "OpenAI", "Codex", contracts.PublicTaskLunaModel, "macOS credential broker", "Keychain project key", "local fixture verified; installation trial pending", BrokerKeyRef},
	}
}

type Connection struct {
	ID            string `json:"id"`
	RouteID       string `json:"route_id"`
	CredentialRef string `json:"credential_ref,omitempty"`
	Enabled       bool   `json:"enabled"`
}

type Repository struct {
	Involvement Involvement     `json:"involvement_preview,omitempty"`
	Scope       contracts.Scope `json:"scope"`
	Allowed     []string        `json:"allowed"`
	Selection   string          `json:"selection,omitempty"`
	Release     *ReleasePolicy  `json:"release,omitempty"`
}

type Config struct {
	Involvement            Involvement             `json:"involvement_preview,omitempty"`
	IncludeGitSHA256Trials bool                    `json:"include_git_sha256_trials,omitempty"`
	Budget                 *contracts.BudgetPolicy `json:"budget,omitempty"`
	SchemaVersion          int                     `json:"schema_version"`
	Connections            []Connection            `json:"connections"`
	Repositories           []Repository            `json:"repositories"`
}

type Snapshot struct {
	Revision string `json:"revision"`
	Config   Config `json:"config"`
}

func Empty() Config {
	return Config{SchemaVersion: contracts.Version, Connections: []Connection{}, Repositories: []Repository{}}
}

func (c Config) Validate() error {
	if !c.Involvement.valid() || c.SchemaVersion != contracts.Version || c.Connections == nil || c.Repositories == nil ||
		len(c.Connections) > maxEntries || len(c.Repositories) > maxEntries {
		return ErrInvalid
	}
	connections := make(map[string]bool, len(c.Connections))
	for _, entry := range c.Connections {
		if !validID(entry.ID) || connections[entry.ID] {
			return ErrInvalid
		}
		switch entry.RouteID {
		case SyntheticRoute:
			if entry.CredentialRef != "" {
				return ErrInvalid
			}
		case BrokerRoute:
			if entry.CredentialRef != BrokerKeyRef {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
		connections[entry.ID] = true
	}
	scopes := make(map[contracts.Scope]bool, len(c.Repositories))
	releaseRepos := make(map[uint64]bool)
	for _, repo := range c.Repositories {
		if !repo.Involvement.valid() || repo.Scope.Validate() != nil || scopes[repo.Scope] || repo.Allowed == nil || len(repo.Allowed) > maxEntries ||
			repo.Release != nil && !repo.Release.valid() {
			return ErrInvalid
		}
		scopes[repo.Scope] = true
		if repo.Release != nil && repo.Release.GitHub != nil {
			id := repo.Release.GitHub.ID
			if releaseRepos[id] {
				return ErrInvalid
			}
			releaseRepos[id] = true
		}
		allowed := make(map[string]bool, len(repo.Allowed))
		for _, id := range repo.Allowed {
			if !connections[id] || allowed[id] {
				return ErrInvalid
			}
			allowed[id] = true
		}
		if repo.Selection != "" && !allowed[repo.Selection] {
			return ErrInvalid
		}
	}
	if c.Budget != nil {
		if !c.Budget.Valid() {
			return ErrInvalid
		}
		for _, r := range c.Budget.Repositories {
			if !scopes[r.Scope] {
				return ErrInvalid
			}
		}
	}
	return nil
}

// Selected returns an enabled connection bound to this exact scope. Loading
// settings does not grant dispatch, spending, or access to a credential.
func (s Snapshot) Selected(scope contracts.Scope) (Connection, error) {
	for _, repo := range s.Config.Repositories {
		if repo.Scope != scope || repo.Selection == "" {
			continue
		}
		for _, entry := range s.Config.Connections {
			if entry.ID == repo.Selection && entry.Enabled {
				return entry, nil
			}
		}
	}
	return Connection{}, ErrDenied
}

// Allows compares the current selection for one repository with its prepared
// connection and route. Changes to other repositories do not void this pin.
func (s Snapshot) Allows(scope contracts.Scope, pin contracts.ProviderSelection) bool {
	connection, err := s.Selected(scope)
	return err == nil && connection.ID == pin.ConnectionID && connection.RouteID == pin.RouteID
}

func validID(id string) bool {
	if len(id) == 0 || len(id) > 32 || id[0] < 'a' || id[0] > 'z' {
		return false
	}
	for _, char := range id {
		if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-') {
			return false
		}
	}
	return true
}
