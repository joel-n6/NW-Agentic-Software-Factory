package github

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ServiceReader is public configuration. No key or installation token crosses
// the helper boundary. The installation is distinct from both writers.
type ServiceReader struct {
	App          AppInstallationTarget `json:"installation"`
	PublicSHA256 string                `json:"public_sha256"`
	BinarySHA256 string                `json:"binary_sha256"`
}
type ReaderBinding struct {
	Journey       bool                             `json:"journey,omitempty"`
	RepairFile    string                           `json:"repair_file,omitempty"`
	ServiceUID    int                              `json:"service_uid"`
	Reader        ServiceReader                    `json:"reader"`
	Repository    contracts.PublicGitHubRepository `json:"repository"`
	Issue         uint64                           `json:"issue,string"`
	PublisherSlug string                           `json:"publisher_slug"`
}

var errReader = errors.New("service reader unavailable")

func (b ReaderBinding) valid() bool {
	a := b.Reader.App
	return (!b.Journey || b.Issue == contracts.JourneyIssue && b.RepairFile == "" && contracts.JourneyRepository(b.Repository)) && (b.RepairFile == "" || b.RepairFile == contracts.RepairTrialFile) && b.ServiceUID > 0 && b.Repository.Validate() == nil && b.Issue != 0 && repositoryName.MatchString(b.PublisherSlug) && a.SchemaVersion == contracts.Version && a.AppID != 0 && a.AccountID != 0 && a.InstallationID != 0 && contracts.IsDigest(b.Reader.BinarySHA256) && contracts.IsDigest(b.Reader.PublicSHA256)
}

func readerPermissions(p map[string]string) bool {
	for _, k := range []string{"pull_requests", "contents", "issues", "checks"} {
		if p[k] != "read" {
			return false
		}
	}
	return len(p) == 4 || len(p) == 5 && p["metadata"] == "read"
}

// ServeReader has a single parent and a bounded lifetime. It never accepts a
// URL, bearer, method, query document, or write payload from another process.
func ServeReader(ctx context.Context, b ReaderBinding, jwt io.Reader, in io.Reader, out io.Writer) error {
	if !b.valid() {
		return errReader
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	api := &appScopeHTTP{client: client, origin: apiOrigin, version: apiVersion, now: time.Now}
	return b.session(ctx, api, jwt, func(token string) error {
		return b.serve(ctx, api, token, in, out)
	})
}

func (b ReaderBinding) session(ctx context.Context, api *appScopeHTTP, jwt io.Reader, run func(string) error) (err error) {
	auth, e := readAppJWT(jwt)
	if e != nil {
		return errReader
	}
	a := b.Reader.App
	repo := b.Repository
	t := Target{Owner: repo.Owner, Repository: repo.Name, RepositoryID: repo.ID}
	var installed installationForRepo
	start, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if _, _, why := api.request(start, "GET", "/repos/"+repo.Owner+"/"+repo.Name+"/installation", auth, "", 200, &installed); why != "" ||
		installed.ID != a.InstallationID || installed.AppID != a.AppID || installed.TargetID != a.AccountID || installed.Account.ID != a.AccountID ||
		installed.Account.Login != repo.Owner || installed.TargetType != "User" || installed.Account.Type != "User" || installed.RepositorySelection != "selected" || string(installed.SuspendedAt) != "null" || !readerPermissions(installed.Permissions) {
		return errReader
	}

	// Do not narrow the inventory to one ID at mint time. An expanded
	// installation must be detected and refused, even on a public repository.
	const payload = `{"permissions":{"contents":"read","checks":"read","issues":"read","pull_requests":"read"}}`
	var minted mintedAppToken
	path := fmt.Sprintf("/app/installations/%d/access_tokens", a.InstallationID)
	if _, _, why := api.request(start, "POST", path, auth, payload, 201, &minted); why != "" || !validAppBearer(minted.Token) {
		return errReader
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), appCleanupTimeout)
		defer stop()
		if _, _, why := api.request(cleanup, "DELETE", "/installation/token", minted.Token, "", 204, nil); why != "" {
			err = errReader
		}
	}()
	var perms map[string]string
	var expires time.Time
	now := api.now()
	if json.Unmarshal(minted.Permissions, &perms) != nil || !readerPermissions(perms) || !optionalMintScopeMatches(minted, t) ||
		json.Unmarshal(minted.ExpiresAt, &expires) != nil || !expires.After(now.Add(46*time.Minute)) || expires.After(now.Add(61*time.Minute)) {
		return errReader
	}
	var scope scopedAppRepositories
	h, _, why := api.request(start, "GET", "/installation/repositories?per_page=2", minted.Token, "", 200, &scope)
	if why != "" || len(h.Values("Link")) > 0 || scope.Total == nil || *scope.Total != 1 || len(scope.Repositories) != 1 ||
		!exactPublicActiveAppRepository(scope.Repositories[0], t, a) || scope.Repositories[0].Visibility != "public" || scope.Repositories[0].Owner.Type != "User" {
		return errReader
	}
	return run(minted.Token)
}

type readMessage struct {
	Path string
	Node string
}
type readResult struct {
	Data  jsontext.Value
	Links []string
}

var readPath = regexp.MustCompile(`^/(pulls/[1-9][0-9]*(/(reviews|files)\?per_page=100)?|issues/[1-9][0-9]*/timeline\?per_page=100|commits/[0-9a-f]+(/check-suites\?per_page=1|/check-runs\?filter=all&per_page=100)?|git/trees/[0-9a-f]+\?recursive=1|contents/docs/trials/unattended\.md\?ref=[0-9a-f]+)$`)
var checkPath = regexp.MustCompile(`^/commits/[0-9a-f]+/check-runs\?app_id=[1-9][0-9]*&check_name=(Codex\+code\+review|Codex\+Security|Factory\+Review\+Policy)&filter=all&page=[1-4]&per_page=50$`)

func (b ReaderBinding) allows(path string) bool {
	if path == "/users/"+url.PathEscape(b.PublisherSlug+"[bot]") {
		return true
	}
	p, ok := strings.CutPrefix(path, "/repos/"+b.Repository.Owner+"/"+b.Repository.Name)
	if !ok {
		return false
	}
	issue := strconv.FormatUint(b.Issue, 10)
	branch := TrialBase
	if b.Journey {
		if b.Issue != contracts.JourneyIssue || !contracts.JourneyRepository(b.Repository) || b.RepairFile != "" {
			return false
		}
		branch = contracts.JourneyBase
		if strings.HasPrefix(p, "/contents/") {
			ref, ok := strings.CutPrefix(p, "/contents/"+contracts.JourneyFile+"?ref=")
			return ok && revision.MatchString(ref)
		}
	}
	switch p {
	case pullsForHead(b.Repository.Owner, trialBranch(b.Issue)), matchingTrialRefs(b.Issue):
		return true
	case "", "/issues/" + issue, "/branches/" + url.PathEscape(branch), "/rules/branches/" + url.PathEscape(branch) + "?per_page=100", "/git/ref/heads/joel/unattended-69-candidate-" + issue:
		return true
	}
	if ref, ok := strings.CutPrefix(p, "/contents/"+contracts.RepairTrialFile+"?ref="); ok {
		return b.RepairFile == contracts.RepairTrialFile && revision.MatchString(ref)
	}
	return readPath.MatchString(p) || checkPath.MatchString(p)
}
func (b ReaderBinding) serve(ctx context.Context, api *appScopeHTTP, token string, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 4096), 4096)
	var nodes = map[string]bool{}
	for sc.Scan() {
		if ctx.Err() != nil {
			return errReader
		}
		var m readMessage
		if json.Unmarshal(sc.Bytes(), &m, json.RejectUnknownMembers(true)) != nil {
			return errReader
		}
		method, path, body := "GET", m.Path, ""
		if m.Node != "" {
			if m.Path != "" || !nodes[m.Node] || !commentNodeID.MatchString(m.Node) {
				return errReader
			}
			data, _ := json.Marshal(map[string]any{"query": summaryQuery, "variables": map[string]string{"id": m.Node}})
			method, path, body = "POST", "/graphql", string(data)
		} else if !b.allows(path) {
			return errReader
		}
		var result readResult
		op, cancel := context.WithTimeout(ctx, timeout)
		h, _, why := api.request(op, method, path, token, body, 200, &result.Data)
		cancel()
		if why != "" || h.Get("X-GitHub-Request-Id") == "" || h.Get("Location") != "" {
			return errReader
		}
		result.Links = h.Values("Link")
		if strings.HasSuffix(path, "/timeline?per_page=100") {
			var events []hostedEvent
			if json.Unmarshal(result.Data, &events) != nil || len(events) >= 100 {
				return errReader
			}
			clear(nodes)
			for _, ev := range events {
				if ev.Event == "commented" && ev.User.ID == connectorBot && strings.HasPrefix(ev.Body, summaryMarker) {
					nodes[ev.NodeID] = true
				}
			}
		}
		raw, e := json.Marshal(result)
		if e != nil {
			return errReader
		}
		if _, e = out.Write(append(raw, '\n')); e != nil {
			return errReader
		}
	}
	return sc.Err()
}
