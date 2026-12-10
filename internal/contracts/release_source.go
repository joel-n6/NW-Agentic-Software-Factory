package contracts

import (
	"crypto/ed25519"
	"encoding/base64"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// LocalReviewAuthority identifies the operator signing disposition of local
// code and security reviews. The private key stays outside the factory.
type LocalReviewAuthority struct {
	Principal string `json:"principal"`
	PublicKey string `json:"public_key"`
}

func (a LocalReviewAuthority) Validate() error {
	key, err := base64.StdEncoding.Strict().DecodeString(a.PublicKey)
	if !IsSlug(a.Principal) || err != nil || len(key) != ed25519.PublicKeySize ||
		base64.StdEncoding.EncodeToString(key) != a.PublicKey {
		return Reject(CodeInvalid, "local review authority requires a principal and an Ed25519 public key")
	}
	return nil
}

var githubOwner = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
var githubRepository = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
var reviewRevision = regexp.MustCompile(`^[0-9a-f]{1,128}$`)
var githubUserLogin = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)

func ValidGitHubUserLogin(login string) bool { return githubUserLogin.MatchString(login) }

// GitHubReviewer pins a reviewed account across a change in login ownership.
type GitHubReviewer struct {
	Login string `json:"login"`
	ID    uint64 `json:"id,string"`
}

func (r GitHubReviewer) Validate() error {
	if r.ID == 0 || !ValidGitHubUserLogin(r.Login) {
		return Reject(CodeInvalid, "reviewer requires a GitHub login and numeric account ID")
	}
	return nil
}

// PublicGitHubRepository identifies a public repository by name and numeric ID.
type PublicGitHubRepository struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
	ID    uint64 `json:"id,string"`
}

func (r PublicGitHubRepository) Validate() error {
	if r.ID == 0 || !githubOwner.MatchString(r.Owner) || !githubRepository.MatchString(r.Name) ||
		r.Name == "." || r.Name == ".." {
		return Reject(CodeInvalid, "supply the exact public GitHub repository name and numeric ID")
	}
	return nil
}

type ReviewCheck struct {
	AppID uint64 `json:"app_id,string"`
	Name  string `json:"name"`
}

type ReviewProfiles struct {
	Code     ReviewCheck `json:"code"`
	Security ReviewCheck `json:"security"`
}

func (p ReviewProfiles) Validate() error {
	const githubActions, githubCodeScanning = 15368, 57789
	for _, check := range []ReviewCheck{p.Code, p.Security} {
		if check.AppID == 0 || check.AppID == githubActions || check.AppID == githubCodeScanning ||
			check.Name == "" || len(check.Name) > 128 || strings.TrimSpace(check.Name) != check.Name ||
			strings.ContainsFunc(check.Name, unicode.IsControl) {
			return Reject(CodeInvalid, "review check requires a dedicated producer and an exact name")
		}
	}
	if p.Code == p.Security {
		return Reject(CodeInvalid, "supply distinct code and security review check identities")
	}
	return nil
}

// MergedReviewTarget pins the PR and exact reviewed head from a retained
// release proposal. The integration revision remains separate from the head.
type MergedReviewTarget struct {
	Scope      Scope
	Repository PublicGitHubRepository
	Branch     string
	Revision   string
	PullID     uint64
	PullNumber uint64
	HeadSHA    string
	MergedAt   time.Time
	Profiles   ReviewProfiles
}

type ReviewPullIdentity struct {
	Scope      Scope  `json:"scope"`
	PullID     uint64 `json:"pull_id,string"`
	PullNumber uint64 `json:"pull_number,string"`
	Base       string `json:"base_sha"`
	Head       string `json:"head_sha"`
}

func (p ReviewPullIdentity) Validate() error {
	if p.Scope.Validate() != nil || p.PullID == 0 || p.PullNumber == 0 ||
		p.Base == p.Head || !reviewRevision.MatchString(p.Base) || !reviewRevision.MatchString(p.Head) {
		return Reject(CodeInvalid, "supply the exact repository scope, PR identity, base, and head")
	}
	return nil
}
