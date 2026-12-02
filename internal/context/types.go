// Package context assembles a bounded, cited packet from trusted local Git pins.
package context

import "github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"

const (
	Version         = 1
	MaxSources      = 32
	MaxSkills       = 8
	MaxBlobBytes    = 16 * 1024
	MaxContentBytes = 64 * 1024

	Available      = "available"
	Missing        = "missing"
	Stale          = "stale"
	Denied         = "denied"
	Unmatched      = "unmatched"
	BudgetExceeded = "budget_exceeded"
)

const (
	Builder  = "builder"
	Reviewer = "reviewer"
)

// Config comes from the operator. Requests cannot select the subject, role,
// local repository path, revision pins, or cross-repository read grants.
type Config struct {
	SchemaVersion int             `json:"schema_version"`
	Subject       contracts.Scope `json:"subject"`
	Role          string          `json:"role"`
	Factory       Pin             `json:"factory"`
	Repositories  []Pin           `json:"repositories"`
	ReadGrants    []ReadGrant     `json:"read_grants,omitempty"`
}

type Pin struct {
	Scope          contracts.Scope `json:"scope"`
	RepositoryPath string          `json:"repository_path"`
	Revision       string          `json:"revision"`
	ContextPaths   []string        `json:"context_paths,omitempty"`
	Skills         []string        `json:"skills,omitempty"`
}

// ReadGrant permits only the named context paths. It never changes the
// subject, grants a Git write, or selects skills from another repository.
type ReadGrant struct {
	From  contracts.Scope `json:"from"`
	To    contracts.Scope `json:"to"`
	Paths []string        `json:"paths"`
}

type Request struct {
	SchemaVersion int      `json:"schema_version"`
	Query         string   `json:"query,omitempty"`
	Sources       []Source `json:"sources,omitempty"`
}

type Source struct {
	Scope    contracts.Scope `json:"scope"`
	Revision string          `json:"revision,omitempty"`
	Path     string          `json:"path"`
}

type Citation struct {
	Scope    contracts.Scope `json:"scope"`
	Revision string          `json:"revision"`
	Path     string          `json:"path"`
	ObjectID string          `json:"object_id"`
	SHA256   string          `json:"sha256"`
}

type RoleDefinition struct {
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Instructions  string `json:"instructions"`
	// WorktreeAccess describes delivery intent. It does not grant or enforce
	// write access. The worker policy and isolation layer enforce permissions.
	WorktreeAccess string `json:"worktree_access"`
}

type Role struct {
	RoleDefinition
	Citation Citation `json:"citation"`
}

type Skill struct {
	Scope    string   `json:"scope"`
	Name     string   `json:"name"`
	Content  string   `json:"content"`
	Citation Citation `json:"citation"`
}

type Result struct {
	Source     Source    `json:"source"`
	Status     string    `json:"status"`
	Citation   *Citation `json:"citation,omitempty"`
	Content    string    `json:"content,omitempty"`
	MatchScore int       `json:"match_score,omitempty"`
}

type Packet struct {
	SchemaVersion int             `json:"schema_version"`
	Subject       contracts.Scope `json:"subject"`
	Query         string          `json:"query,omitempty"`
	Role          Role            `json:"role"`
	Skills        []Skill         `json:"skills"`
	Results       []Result        `json:"results"`
	Digest        string          `json:"digest,omitempty"`
}
