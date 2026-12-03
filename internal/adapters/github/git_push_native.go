//go:build darwin || linux

package github

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	gitPushOrigin      = "https://github.com"
	gitPushBinary      = "/usr/bin/git"
	gitPushOutputLimit = 8 << 10
)

func gitPushAvailable() error {
	info, err := os.Stat(gitPushBinary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return contracts.Reject(contracts.CodeInvalid, "branch publication requires an executable system Git at /usr/bin/git")
	}
	return nil
}

// The caller provides the private bare store restored from the verified Git
// bundle. The object format has been independently confirmed on GitHub.
func pushGitCandidate(ctx context.Context, objectDir string, target Target, objectFormat, token string) GitPushObservation {
	return pushGitCandidateAt(ctx, objectDir, target, objectFormat, token, gitPushOrigin, "")
}

// caPath is used only by the loopback TLS fixture. Production uses the system
// trust store and the fixed HTTPS origin.
func pushGitCandidateAt(ctx context.Context, objectDir string, target Target, objectFormat, token, origin, caPath string) GitPushObservation {
	notAttempted := func(reason string) GitPushObservation {
		return GitPushObservation{State: "not_attempted", Reason: reason}
	}
	if !filepath.IsAbs(objectDir) || !validAppBearer(token) ||
		!ownerName.MatchString(target.Owner) || !repositoryName.MatchString(target.Repository) ||
		target.Repository == "." || target.Repository == ".." ||
		target.RepositoryID == 0 || target.RepositoryID != target.HeadRepositoryID ||
		target.BaseBranch != "main" || !strings.HasPrefix(target.HeadBranch, "factory-fixture/") || !validRef(target.HeadBranch) ||
		!revision.MatchString(target.HeadSHA) || (objectFormat != "sha1" && objectFormat != "sha256") {
		return notAttempted("invalid_git_push_input")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if result, _, err := pushGitCommand(ctx, objectDir, nil, "rev-parse", "--is-bare-repository", "--show-object-format"); err != nil ||
		result != "true\n"+objectFormat+"\n" {
		return notAttempted("git_object_store_format_unconfirmed")
	}
	if result, _, err := pushGitCommand(ctx, objectDir, nil, "rev-parse", "--verify", "--end-of-options", target.HeadSHA+"^{commit}"); err != nil ||
		result != target.HeadSHA+"\n" {
		return notAttempted("git_candidate_unconfirmed")
	}

	remote := origin + "/" + target.Owner + "/" + target.Repository + ".git"
	ref := "refs/heads/" + target.HeadBranch
	refspec := target.HeadSHA + ":" + ref
	auth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	header := "http." + remote + ".extraHeader"
	// Close each HTTP/1.1 connection so libcurl cannot retry a lost POST
	// on what it believes was a stale reused connection.
	settings := []string{"GIT_ALLOW_PROTOCOL=https", "GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=" + header, "GIT_CONFIG_VALUE_0=Authorization: Basic " + auth,
		"GIT_CONFIG_KEY_1=" + header, "GIT_CONFIG_VALUE_1=Connection: close"}
	args := []string{"-c", "http.followRedirects=false", "-c", "http.proxy=", "-c", "http.sslVerify=true",
		"-c", "http.version=HTTP/1.1", "-c", "credential.helper="}
	if caPath != "" {
		args = append(args, "-c", "http.sslCAInfo="+caPath)
	}
	args = append(args, "push", "--porcelain", "--no-verify", "--no-follow-tags", "--signed=false",
		"--recurse-submodules=no", "--force-with-lease="+ref+":", "--", remote, refspec)
	result, started, err := pushGitCommand(ctx, objectDir, settings, args...)
	if !started {
		return notAttempted("git_push_start_unconfirmed")
	}
	if err == nil {
		switch pushAcknowledgement(result, refspec) {
		case '*':
			return GitPushObservation{State: "new_ref_acknowledged", Reason: "git_reported_new_ref", ProcessStarted: true}
		case '=':
			return GitPushObservation{State: "already_current", Reason: "git_reported_ref_already_current", ProcessStarted: true}
		}
	}
	return GitPushObservation{State: "unconfirmed", Reason: "git_push_outcome_unconfirmed", ProcessStarted: true}
}

func pushAcknowledgement(output, refspec string) byte {
	var identified byte
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			continue
		}
		if identified != 0 || fields[1] != refspec || len(fields[0]) != 1 {
			return 0
		}
		switch {
		case fields[0] == "*" && fields[2] == "[new branch]":
			identified = '*'
		case fields[0] == "=" && fields[2] == "[up to date]":
			identified = '='
		default:
			return 0
		}
	}
	return identified
}

// Only this adapter's local object checks and single push use this private
// process helper. No caller receives Git's diagnostic text.
func pushGitCommand(ctx context.Context, objectDir string, env []string, args ...string) (string, bool, error) {
	flags := []string{"--git-dir=.", "--no-replace-objects", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.fsmonitor=false", "-c", "maintenance.auto=false"}
	cmd := exec.CommandContext(ctx, gitPushBinary, append(flags, args...)...)
	cmd.Dir = objectDir
	cmd.Env = append([]string{
		"PATH=/usr/bin:/bin", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
	}, env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// The HTTPS helper and pack process may still hold the credential or
		// the transport after the parent exits. Signal the entire group.
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	var output boundedPushOutput
	cmd.Stdout = &output
	if err := cmd.Start(); err != nil {
		return "", false, err
	}
	err := cmd.Wait()
	return output.String(), true, err
}

type boundedPushOutput struct {
	bytes.Buffer
}

func (o *boundedPushOutput) Write(data []byte) (int, error) {
	if len(data) > gitPushOutputLimit-o.Len() {
		return 0, errors.New("Git output exceeded the push limit")
	}
	return o.Buffer.Write(data)
}
