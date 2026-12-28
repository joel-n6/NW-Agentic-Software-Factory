//go:build integration

package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
	"golang.org/x/sys/unix"
)

// Only inside a disposable Linux container with an empty, private /Library
// tmpfs. The two binaries run as distinct unprivileged users. No real
// enrollment, trial, provider request, login or launch service is involved.
func TestDisposableNoticeConsole(t *testing.T) {
	if os.Getenv("FACTORY_DISPOSABLE_NOTICE") != "1" {
		t.Skip("requires disposable notice container")
	}
	var fs unix.Statfs_t
	entries, err := os.ReadDir("/Library")
	if os.Geteuid() != 0 || err != nil || len(entries) != 0 || unix.Statfs("/Library", &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		t.Fatal("requires empty /Library tmpfs")
	}
	base := filepath.Dir(reviewHome)
	run := filepath.Join(base, "notice-run")
	const service, owner, group = 65533, 65534, 65532
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(base, 0755))
	must(os.Mkdir(run, 0710))
	must(os.Chown(run, service, group))
	must(os.Chmod(run, 0710))
	must(os.Mkdir(reviewHome, 0700))
	must(os.Chown(reviewHome, service, service))
	write := func(path string, value any, uid, gid int, mode os.FileMode) []byte {
		t.Helper()
		data, err := json.Marshal(value)
		must(err)
		data = append(data, '\n')
		must(os.WriteFile(path, data, mode))
		must(os.Chown(path, uid, gid))
		must(os.Chmod(path, mode))
		return data
	}
	c := trialController{Scope: contracts.Scope{ProjectID: "demo", RepositoryID: "first", SourceID: "test"}, Revision: contracts.SHA256([]byte("revision"))}
	config := write(filepath.Join(reviewHome, "controller.json"), c, service, service, 0600)
	binding := operator.NoticeBinding{Installation: contracts.SHA256(config), Scope: c.Scope, Revision: c.Revision, ServiceUID: service, OperatorUID: owner}
	pin := filepath.Join(base, "notice.json")
	write(pin, binding, 0, group, 0640)
	settings := filepath.Join(reviewHome, "providers.json")
	write(settings, providerconfig.Snapshot{Revision: c.Revision, Config: providerconfig.Empty()}, service, service, 0600)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	command := func(uid uint32, name string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, filepath.Join("/fixture", name), args...)
		cmd.Env = []string{"HOME=/tmp"}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: group}}
		cmd.Stderr = os.Stderr
		t.Cleanup(func() {
			if cmd.Process != nil && cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		return cmd
	}
	start := func() *exec.Cmd {
		t.Helper()
		daemon := command(service, "factoryd", "--serve-startup-notices")
		must(daemon.Start())
		for i := 0; i < 300; i++ {
			info, err := os.Lstat(filepath.Join(run, "notice.sock"))
			if err == nil && info.Mode()&os.ModeSocket != 0 && info.Mode().Perm() == 0620 {
				return daemon
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("notice socket unavailable")
		return nil
	}
	stop := func(cmd *exec.Cmd) {
		t.Helper()
		must(cmd.Process.Signal(syscall.SIGTERM))
		must(cmd.Wait())
	}
	daemon := start()
	gui := command(owner, "factory", "gui", "--startup-notices")
	pipe, err := gui.StdoutPipe()
	must(err)
	must(gui.Start())
	scanner := bufio.NewScanner(pipe)
	if !scanner.Scan() {
		t.Fatal("no console")
	}
	url := strings.TrimPrefix(scanner.Text(), "Factory console: ")
	if !strings.HasPrefix(url, "http://127.0.0.1:") || !scanner.Scan() {
		t.Fatal("missing local session")
	}
	token := strings.TrimPrefix(scanner.Text(), "Access code: ")
	type notice struct {
		ID           string `json:"id"`
		Repository   string `json:"repository"`
		Revision     string `json:"revision"`
		Acknowledged bool   `json:"acknowledged"`
		ReadOnly     bool   `json:"read_only"`
	}
	call := func(ack *notice, status int) *notice {
		t.Helper()
		var body bytes.Buffer
		method := "GET"
		if ack != nil {
			method = "POST"
			must(json.NewEncoder(&body).Encode(map[string]string{"id": ack.ID, "repository": ack.Repository, "revision": ack.Revision}))
		}
		req, err := http.NewRequestWithContext(ctx, method, url+"api/startup-notice", &body)
		must(err)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Origin", strings.TrimSuffix(url, "/"))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		must(err)
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("got %d, want %d", resp.StatusCode, status)
		}
		var result struct {
			Notice *notice `json:"notice"`
		}
		if status == 200 {
			must(json.NewDecoder(resp.Body).Decode(&result))
		}
		return result.Notice
	}
	if call(nil, 200) != nil {
		t.Fatal("unexpected notice")
	}
	scope, err := contracts.Digest(c.Scope)
	must(err)
	hold := newStartupHold(c, time.Now().UTC(), providerconfig.ErrDenied)
	raw := write(filepath.Join(reviewHome, "startup-"+scope+"-"+c.Revision+".json"), hold, service, service, 0600)
	n := call(nil, 200)
	if n == nil || n.ID != contracts.SHA256(raw) || n.Repository != c.Scope.RepositoryID || n.Revision != c.Revision || n.ReadOnly || n.Acknowledged {
		t.Fatal("wrong notice")
	}
	stop(daemon)
	call(nil, 503)
	daemon = start()
	if current := call(nil, 200); current == nil || *current != *n {
		t.Fatal("lost notice after restart")
	}
	stale := *n
	stale.Repository = "other"
	call(&stale, 409)
	write(settings, providerconfig.Snapshot{Revision: contracts.SHA256([]byte("changed")), Config: providerconfig.Empty()}, service, service, 0600)
	call(n, 503)
	n.ReadOnly = true
	if current := call(nil, 200); current == nil || *current != *n {
		t.Fatal("stale acknowledgment changed the hold")
	}
	write(settings, providerconfig.Snapshot{Revision: c.Revision, Config: providerconfig.Empty()}, service, service, 0600)
	n.ReadOnly = false
	got := call(n, 200)
	n.Acknowledged = true
	if got == nil || *got != *n {
		t.Fatal("missing acknowledgment")
	}
	stop(daemon)
	daemon = start()
	if current := call(nil, 200); current == nil || *current != *n {
		t.Fatal("lost acknowledgment after restart")
	}
	must(os.Chmod(pin, 0660))
	call(nil, 503)
	stop(gui)
	stop(daemon)
}
