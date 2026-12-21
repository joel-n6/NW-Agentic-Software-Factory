package github

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type reviewReadKey struct{}
type reviewReader struct {
	binary, home, root string
	service            *readPipe
}

// WithReviewCLI confines signed-in reads to the saved public repository for
// one command. The caller owns cleanup. App requests never use this reader.
func WithReviewCLI(ctx context.Context, repo contracts.PublicGitHubRepository, path, digest string) (context.Context, func(), error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || repo.Validate() != nil {
		return ctx, nil, contracts.Reject(contracts.CodeInvalid, "review reads need a saved public repository and local home")
	}
	binary, cleanup, err := snapshotGitHubCLI(path, digest)
	if err != nil {
		return ctx, nil, err
	}
	name := repo.Owner + "/" + repo.Name
	reader := reviewReader{binary: binary, home: home, root: "/repos/" + name}
	var observed appRepository
	if _, why := reader.get(ctx, reader.root, &observed); why != "" {
		cleanup()
		return ctx, nil, contracts.Reject(contracts.CodeUnknown, "GitHub CLI repository read failed: "+why)
	}
	if observed.ID != repo.ID || !strings.EqualFold(observed.FullName, name) || observed.Visibility != "public" || !appFalse(observed.Private) || !appFalse(observed.Archived) || !appFalse(observed.Disabled) {
		cleanup()
		return ctx, nil, contracts.Reject(contracts.CodeConflict, "signed-in reads require the exact active public repository")
	}
	return context.WithValue(ctx, reviewReadKey{}, reader), cleanup, nil
}

func (r reviewReader) command(ctx context.Context, path string) *exec.Cmd {
	return r.ownerCommand(ctx, path, apiVersion, "")
}

// The merge reviewer lookup also reads the exact named contributor account.
// Never make that exception available to general repository reads.
func (r reviewReader) ownerCommand(ctx context.Context, path, version, contributor string) *exec.Cmd {
	if version != apiVersion && version != "2022-11-28" {
		return nil
	}
	if contracts.ValidGitHubUserLogin(strings.TrimSuffix(contributor, "[bot]")) &&
		path == "/users/"+url.PathEscape(contributor) && version == apiVersion {
		return r.versionedGET(ctx, path, version)
	}
	u, err := url.ParseRequestURI(path)
	if err != nil || u.IsAbs() || u.Host != "" || strings.ContainsAny(path, "{}#\\\r\n") || strings.ContainsAny(u.Path, "{}\\%") ||
		(u.Path != r.root && !strings.HasPrefix(u.Path, r.root+"/")) {
		return nil
	}
	for _, segment := range strings.Split(u.Path[1:], "/") {
		if !refPart.MatchString(segment) && !repositoryName.MatchString(segment) || segment == "." || segment == ".." {
			return nil
		}
	}
	return r.versionedGET(ctx, path, version)
}

func (r reviewReader) versionedGET(ctx context.Context, path, version string) *exec.Cmd {
	return r.api(ctx, "--hostname", "github.com", "--method", "GET", "--include",
		"-H", "Accept: application/vnd.github+json", "-H", "Cache-Control: no-cache", "-H", "X-GitHub-Api-Version: "+version, path)
}

func (r reviewReader) api(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.binary, append([]string{"api"}, args...)...)
	cmd.Dir = filepath.Dir(r.binary)
	cmd.Env = []string{"HOME=" + r.home, "PATH=/usr/bin:/bin", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_NO_EXTENSION_UPDATE_NOTIFIER=1", "GH_PAGER=cat", "NO_COLOR=1"}
	cmd.WaitDelay = time.Second
	return cmd
}

func (r reviewReader) get(ctx context.Context, path string, out any) (http.Header, string) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if r.service != nil {
		return r.service.read(ctx, readMessage{Path: path}, out)
	}
	cmd := r.command(ctx, path)
	return reviewOutput(ctx, cmd, out)
}

func reviewOutput(ctx context.Context, cmd *exec.Cmd, out any) (http.Header, string) {
	if cmd == nil {
		return nil, "review_path_out_of_scope"
	}
	var capture boundedAttestationOutput
	cmd.Stdout = &capture
	if runVerifierProcess(ctx, cmd) != nil || capture.overflow || ctx.Err() != nil {
		return nil, "review_cli_unavailable"
	}
	return decodeReviewRead(capture.data.Bytes(), out)
}

// gh api --include emits a status line, headers, and the decoded body.
// Keep pagination headers so existing completeness checks still apply.
func decodeReviewRead(raw []byte, out any) (http.Header, string) {
	if len(raw) > maxBody+(64<<10) {
		return nil, "response_unconfirmed"
	}
	reader := bufio.NewReader(bytes.NewReader(raw))
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		return nil, "response_unconfirmed"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Location") != "" || resp.Header.Get("X-GitHub-Request-Id") == "" {
		return nil, "response_unconfirmed"
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(data) > maxBody || json.Unmarshal(data, out) != nil {
		return nil, "response_unconfirmed"
	}
	if _, err = reader.Peek(1); err != io.EOF {
		return nil, "response_unconfirmed"
	}
	return resp.Header, ""
}
