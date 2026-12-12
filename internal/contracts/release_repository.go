package contracts

import (
	"regexp"
	"strings"
)

var githubReleaseOwner = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
var githubReleaseRepository = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

// PublicGitHubRepository identifies a public repository by name and numeric ID.
type PublicGitHubRepository struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
	ID    uint64 `json:"id,string"`
}

// Same reports whether two pins name the same repository. GitHub treats owner
// and repository names case-insensitively, so the numeric ID must match
// exactly while the names may differ only in letter case.
func (r PublicGitHubRepository) Same(other PublicGitHubRepository) bool {
	return r.ID == other.ID && strings.EqualFold(r.Owner, other.Owner) && strings.EqualFold(r.Name, other.Name)
}

func (r PublicGitHubRepository) Validate() error {
	if r.ID == 0 || !githubReleaseOwner.MatchString(r.Owner) || !githubReleaseRepository.MatchString(r.Name) ||
		r.Name == "." || r.Name == ".." {
		return Reject(CodeInvalid, "supply the exact public GitHub repository name and numeric ID")
	}
	return nil
}
