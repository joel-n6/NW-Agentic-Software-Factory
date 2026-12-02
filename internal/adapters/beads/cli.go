package beads

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func qualifyExecutable(path string) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return contracts.Reject(contracts.CodeInvalid, "the pinned Beads intake profile requires macOS arm64")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return contracts.Reject(contracts.CodeInvalid, "Beads executable must use its canonical path")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 ||
		info.Mode().Perm()&0022 != 0 || info.Size() > 256*1024*1024 {
		return contracts.Reject(contracts.CodeInvalid, "Beads executable must be regular, executable and protected from other users' writes")
	}
	file, err := os.Open(path)
	if err != nil {
		return contracts.WithCause(contracts.CodeInvalid, "cannot verify Beads executable", err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return contracts.Reject(contracts.CodeConflict, "Beads executable changed while opening")
	}
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(file, info.Size()+1))
	if err != nil || size != info.Size() || hex.EncodeToString(hash.Sum(nil)) != BeadsSHA256 {
		return contracts.Reject(contracts.CodeConflict, "Beads executable does not match the qualified release digest")
	}
	return nil
}

func validateWorkspace(source Source) (string, error) {
	canonical, err := filepath.EvalSymlinks(source.Workspace)
	if err != nil || canonical != source.Workspace {
		return "", contracts.Reject(contracts.CodeInvalid, "Beads workspace must use its canonical path")
	}
	directory := filepath.Join(source.Workspace, ".beads")
	for _, path := range []string{source.Workspace, directory} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
			return "", contracts.Reject(contracts.CodeInvalid, "Beads workspace and metadata directory must be real directories protected from other users' writes")
		}
	}
	for _, name := range []string{".env", "redirect", "routes.jsonl", "routes", "credentials.json"} {
		if _, err := os.Lstat(filepath.Join(directory, name)); !errors.Is(err, os.ErrNotExist) {
			return "", contracts.Reject(contracts.CodeConflict, "Beads workspace contains unsupported credential or routing configuration")
		}
	}
	var metadata struct {
		Database       string `json:"database"`
		Backend        string `json:"backend"`
		DoltMode       string `json:"dolt_mode"`
		DoltServerHost string `json:"dolt_server_host"`
		DoltServerPort int    `json:"dolt_server_port"`
		DoltDatabase   string `json:"dolt_database"`
		ProjectID      string `json:"project_id"`
	}
	raw, err := readWorkspaceFile(directory, "metadata.json")
	if err != nil {
		return "", err
	}
	if err := jsoninput.Decode(raw, &metadata); err != nil {
		return "", err
	}
	if metadata.Database != "dolt" || metadata.Backend != "dolt" || metadata.DoltMode != "server" ||
		metadata.DoltServerHost != "127.0.0.1" || metadata.DoltServerPort != source.Port ||
		metadata.DoltDatabase != source.Database || metadata.ProjectID != source.BeadsProjectID {
		return "", contracts.Reject(contracts.CodeConflict, "Beads workspace metadata does not match its source enrollment")
	}
	port, err := readWorkspaceFile(directory, "dolt-server.port")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(port)) != strconv.Itoa(source.Port) {
		return "", contracts.Reject(contracts.CodeConflict, "Beads workspace port file does not match its source enrollment")
	}
	config, err := readWorkspaceFile(directory, "config.yaml")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(config), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			return "", contracts.Reject(contracts.CodeConflict, "Beads workspace must use the qualified default configuration")
		}
	}
	return directory, nil
}

func readWorkspaceFile(directory, name string) ([]byte, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, contracts.WithCause(contracts.CodeInvalid, "cannot open the enrolled Beads directory", err)
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return nil, contracts.Reject(contracts.CodeInvalid, "Beads route files must be regular and protected from other users' writes")
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, contracts.WithCause(contracts.CodeInvalid, "cannot read the enrolled Beads route file", err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, contracts.Reject(contracts.CodeInvalid, "Beads route file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(file, jsoninput.MaxBytes+1))
	if err != nil || len(data) > jsoninput.MaxBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, contracts.Reject(contracts.CodeInvalid, "Beads route file must be bounded UTF-8 text")
	}
	return data, nil
}

type limitedOutput struct{ bytes.Buffer }

func (b *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > MaxOutputBytes-b.Len() {
		return 0, errors.New("Beads output exceeded the byte limit")
	}
	return b.Buffer.Write(p)
}

func cliReader(executable string, qualify func(string) error) reader {
	return func(ctx context.Context, source Source, args ...string) ([]byte, error) {
		directory, err := validateWorkspace(source)
		if err != nil {
			return nil, err
		}
		temporary, err := os.MkdirTemp("", "factory-beads-read-")
		if err != nil {
			return nil, contracts.WithCause(contracts.CodeUnknown, "cannot prepare the private Beads process home", err)
		}
		defer os.RemoveAll(temporary)
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, append([]string{"--readonly", "--sandbox", "--json", "--no-color"}, args...)...)
		cmd.Dir = source.Workspace
		cmd.Env = []string{
			"PATH=/usr/bin:/bin", "HOME=" + temporary, "XDG_CONFIG_HOME=" + temporary, "XDG_CACHE_HOME=" + temporary,
			"TMPDIR=" + temporary, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=", "GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=beads.role", "GIT_CONFIG_VALUE_0=maintainer",
			"BD_DISABLE_METRICS=1", "BD_OTEL_ENABLED=false", "BD_NO_HOOKS=1", "BD_NON_INTERACTIVE=1",
			"BEADS_DIR=" + directory, "BEADS_DOLT_AUTO_START=0", "BEADS_DOLT_SERVER_HOST=127.0.0.1",
			"BEADS_DOLT_SERVER_PORT=" + strconv.Itoa(source.Port), "BEADS_DOLT_SERVER_USER=root",
		}
		cmd.WaitDelay = time.Second
		var output limitedOutput
		cmd.Stdout, cmd.Stderr = &output, io.Discard
		// Open verifies the initial installation. Recheck the same path on
		// every call in case the installed binary changed since Open.
		if err := qualify(executable); err != nil {
			return nil, err
		}
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return nil, contracts.WithCause(contracts.CodeUnknown, "Beads read was cancelled or reached its deadline", ctx.Err())
			}
			return nil, contracts.WithCause(contracts.CodeUnknown, "qualified Beads read was refused, unavailable or exceeded its output limit", err)
		}
		return output.Bytes(), nil
	}
}
