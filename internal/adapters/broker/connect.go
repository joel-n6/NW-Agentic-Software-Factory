package broker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

const connectLabel = "org.nwagentic.software-factory.openai-connect"

var (
	connectPending = make(chan struct{}, 1)
	denyACLLine    = regexp.MustCompile(`^\s*\d+: (?:user|group):[^ \t]+ deny [a-z_,]+$`)
	errConnect     = errors.New("the installed OpenAI prompt is unavailable")
	ErrConnectBusy = errors.New("an OpenAI prompt is already open")
)

// ConnectAvailable describes the installed enrollment mode. The actual
// executable and its access controls are verified when the user opens it.
func ConnectAvailable() bool {
	uid := os.Geteuid()
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || uid <= 0 || os.Getuid() != uid {
		return false
	}
	root := filepath.Dir(brokerRunPath)
	return exactConnectMarker(filepath.Join(root, "controller.uid"), strconv.Itoa(uid)+"\n") &&
		exactConnectMarker(filepath.Join(root, "keychain.mode"), "system\n")
}

func exactConnectMarker(path, expected string) bool {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Mode() != 0444 || !controlOwner(info, 0) || info.Size() != int64(len(expected)) {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(len(expected)+1)))
	return err == nil && string(data) == expected
}

// StartConnect opens only the administrator-installed native prompt. Its
// arguments, streams and environment carry no input from the browser.
func StartConnect(ctx context.Context) (<-chan string, error) {
	return startPrompt(ctx, "", "ready")
}

// StartReplace opens the same prompt to save a new key in place of the
// saved one. The mode is a fixed argument, never browser input.
func StartReplace(ctx context.Context) (<-chan string, error) {
	return startPrompt(ctx, "replace", "ready")
}

// StartRemove opens the prompt's removal confirmation. The removal is
// confirmed only once the broker reports no readable key.
func StartRemove(ctx context.Context) (<-chan string, error) {
	return startPrompt(ctx, "remove", "removed")
}

func startPrompt(ctx context.Context, mode, done string) (<-chan string, error) {
	select {
	case connectPending <- struct{}{}:
	default:
		return nil, ErrConnectBusy
	}
	prompt, err := startConnect(ctx, mode)
	if err != nil {
		<-connectPending
		return nil, err
	}
	result := make(chan string, 1)
	go func() {
		defer close(result)
		defer func() { <-connectPending }()
		err := prompt.Wait()
		var exit *exec.ExitError
		switch {
		case err == nil:
			result <- confirmPrompt(done, CredentialStatus(context.Background()))
		case errors.As(err, &exit) && exit.ExitCode() == 2:
			result <- "canceled"
		default:
			result <- "failed"
		}
	}()
	return result, nil
}

// confirmPrompt maps the broker's readback after a prompt that reported
// success. A save needs a readable key; a removal needs an unavailable one.
func confirmPrompt(done, status string) string {
	if done == "removed" && status == "keychain-unavailable" || done != "removed" && status == "keychain-readable" {
		return done
	}
	return "unconfirmed"
}

func startConnect(ctx context.Context, mode string) (*exec.Cmd, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	root := filepath.Dir(brokerRunPath)
	if !protectedConnectDirectory(ctx, root) || !ConnectAvailable() ||
		!protectedConnectACL(ctx, filepath.Join(root, "controller.uid"), false) ||
		!protectedConnectACL(ctx, filepath.Join(root, "keychain.mode"), false) {
		return nil, errConnect
	}
	path := filepath.Join(root, "factory-openai-connect")
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != 0755 || !controlOwner(info, 0) || !protectedConnectACL(ctx, path, false) {
		return nil, errConnect
	}
	signature := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict",
		"-R=identifier \""+connectLabel+"\"", path)
	signature.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	if signature.Run() != nil {
		return nil, errConnect
	}
	var args []string
	if mode != "" {
		args = []string{mode}
	}
	prompt := exec.Command(path, args...)
	prompt.Dir = "/"
	prompt.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	if prompt.Start() != nil {
		return nil, errConnect
	}
	return prompt, nil
}

func protectedConnectDirectory(ctx context.Context, path string) bool {
	if parent := filepath.Dir(path); parent != path && !protectedConnectDirectory(ctx, parent) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode().Perm()&0o022 == 0 && controlOwner(info, 0) &&
		protectedConnectACL(ctx, path, true)
}

func protectedConnectACL(ctx context.Context, path string, allowDeny bool) bool {
	command := exec.CommandContext(ctx, "/bin/ls", "-lde", path)
	command.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	listing, err := command.Output()
	if err != nil {
		return false
	}
	rows := bytes.Split(bytes.TrimRight(listing, "\n"), []byte("\n"))
	for _, entry := range rows[1:] {
		if !allowDeny || !denyACLLine.Match(entry) {
			return false
		}
	}
	return len(rows[0]) != 0
}
