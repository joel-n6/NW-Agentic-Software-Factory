package context

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const maxRepositories = 16

func validateConfig(cfg Config) error {
	if cfg.SchemaVersion != Version || (cfg.Role != Builder && cfg.Role != Reviewer) ||
		len(cfg.Repositories) == 0 || len(cfg.Repositories) > maxRepositories || len(cfg.ReadGrants) >= maxRepositories {
		return contracts.Reject(contracts.CodeInvalid, "unsupported context config, role, repository count, or grant count")
	}
	if err := cfg.Subject.Validate(); err != nil {
		return err
	}
	if len(cfg.Factory.ContextPaths) != 0 {
		return contracts.Reject(contracts.CodeInvalid, "factory pin selects roles or factory skills; use a repository pin for context paths")
	}
	if err := validatePin(cfg.Factory); err != nil {
		return err
	}

	pins := make(map[contracts.Scope]Pin, len(cfg.Repositories))
	repos := make(map[[2]string]bool, len(cfg.Repositories))
	paths := make(map[string]bool, len(cfg.Repositories))
	for _, pin := range cfg.Repositories {
		if err := validatePin(pin); err != nil {
			return err
		}
		repo := [2]string{pin.Scope.ProjectID, pin.Scope.RepositoryID}
		path := filepath.Clean(pin.RepositoryPath)
		if canonical, err := filepath.EvalSymlinks(path); err == nil {
			path = canonical
		}
		if repos[repo] || paths[path] {
			return contracts.Reject(contracts.CodeConflict, "duplicate repository identity or configured path")
		}
		repos[repo], paths[path] = true, true
		pins[pin.Scope] = pin
	}
	subject, exists := pins[cfg.Subject]
	if !exists {
		return contracts.Reject(contracts.CodeInvalid, "trusted subject scope must be enrolled")
	}
	if len(cfg.Factory.Skills)+len(subject.Skills) > MaxSkills {
		return contracts.Reject(contracts.CodeInvalid, "factory and project skill count exceeds 8")
	}

	grants := make(map[contracts.Scope]bool, len(cfg.ReadGrants))
	for _, grant := range cfg.ReadGrants {
		target, found := pins[grant.To]
		if grant.From != cfg.Subject || grant.To == cfg.Subject || !found || grants[grant.To] || len(grant.Paths) == 0 {
			return contracts.Reject(contracts.CodeInvalid, "read grants must uniquely bind the subject to an enrolled repository")
		}
		if err := validatePaths(grant.Paths); err != nil {
			return err
		}
		for _, path := range grant.Paths {
			if !slices.Contains(target.ContextPaths, path) {
				return contracts.Reject(contracts.CodeInvalid, "read grant path is outside the enrolled context paths")
			}
		}
		grants[grant.To] = true
	}
	return nil
}

func validatePin(pin Pin) error {
	if err := pin.Scope.Validate(); err != nil {
		return err
	}
	if !validRevision(pin.Revision) || !filepath.IsAbs(pin.RepositoryPath) ||
		len(pin.RepositoryPath) > 4096 || !utf8.ValidString(pin.RepositoryPath) ||
		strings.ContainsFunc(pin.RepositoryPath, unicode.IsControl) || len(pin.Skills) > MaxSkills {
		return contracts.Reject(contracts.CodeInvalid, "repository pin requires an absolute directory, a measured commit ID, and bounded skill selection")
	}
	if err := validatePaths(pin.ContextPaths); err != nil {
		return err
	}
	seen := make(map[string]bool, len(pin.Skills))
	for _, name := range pin.Skills {
		// Scope validation supplies the same safe path-segment syntax used by IDs.
		if (contracts.Scope{ProjectID: name, RepositoryID: name, SourceID: name}).Validate() != nil || seen[name] {
			return contracts.Reject(contracts.CodeInvalid, "invalid or duplicate skill name")
		}
		seen[name] = true
	}
	return nil
}

func validatePaths(paths []string) error {
	if len(paths) > MaxSources {
		return contracts.Reject(contracts.CodeInvalid, "context path count exceeds 32")
	}
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		if !validPath(path) || seen[path] {
			return contracts.Reject(contracts.CodeInvalid, "invalid or duplicate context path")
		}
		seen[path] = true
	}
	return nil
}

func validPath(path string) bool {
	if len(path) > 512 || path == "." || !fs.ValidPath(path) || strings.Contains(path, "\\") ||
		strings.ContainsFunc(path, unicode.IsControl) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

func validText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	})
}

func validRevision(revision string) bool {
	return revision != "" && len(revision) <= 256 && utf8.ValidString(revision) &&
		!strings.ContainsFunc(revision, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
}
