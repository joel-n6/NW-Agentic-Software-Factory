//go:build integration

package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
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
	// Exercise both kernel peer checks before the console fixture.
	server := command(service, "check", "-test.run=^TestRunSocketChild$")
	must(server.Start())
	for i := 0; i < 300; i++ {
		if info, e := os.Lstat(filepath.Join(run, "run.sock")); e == nil && info.Mode().Perm() == 0620 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	client := command(owner, "check", "-test.run=^TestRunSocketChild$")
	client.Stdout = os.Stderr
	must(client.Run())
	must(server.Wait())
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
		Trial        *operator.TrialNotice `json:"trial"`
		Reason       string                `json:"reason"`
		ID           string                `json:"id"`
		Repository   string                `json:"repository"`
		Revision     string                `json:"revision"`
		Acknowledged bool                  `json:"acknowledged"`
		ReadOnly     bool                  `json:"read_only"`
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
	claim := func(n *notice, want bool) {
		t.Helper()
		var body bytes.Buffer
		must(json.NewEncoder(&body).Encode(map[string]string{"id": n.ID, "repository": n.Repository, "revision": n.Revision}))
		req, err := http.NewRequestWithContext(ctx, "POST", url+"api/startup-notice/claim", &body)
		must(err)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Origin", strings.TrimSuffix(url, "/"))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		must(err)
		defer resp.Body.Close()
		var v struct {
			ID       string
			Announce bool
		}
		must(json.NewDecoder(resp.Body).Decode(&v))
		if resp.StatusCode != 200 || v.ID != n.ID || v.Announce != want {
			t.Fatal("unexpected announcement", resp.StatusCode, v)
		}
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
	claim(n, true)
	stop(daemon)
	call(nil, 503)
	daemon = start()
	if current := call(nil, 200); current == nil || *current != *n {
		t.Fatal("lost notice after restart")
	}
	claim(n, false)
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
	// An interrupted controller releases the admission lock without running
	// defers. The inbox must recover the pending write, not replay it.
	child := command(service, "check", "-test.run=^TestInterruptedPublicationChild$")
	ready, err := child.StdoutPipe()
	must(err)
	must(child.Start())
	signal := bufio.NewScanner(ready)
	if !signal.Scan() || signal.Text() != "reserved" {
		t.Fatal("missing child reservation")
	}
	if call(nil, 200) != nil {
		t.Fatal("reported an active publication as interrupted")
	}
	must(child.Process.Kill())
	if child.Wait() == nil {
		t.Fatal("expected abrupt exit")
	}
	stop(daemon)
	daemon = start()
	pending := call(nil, 200)
	if pending == nil || pending.Acknowledged || pending.Reason != "trial_uncertain" || pending.Trial == nil ||
		pending.Trial.Issue != 60 || pending.Trial.Head != controlDigest("fixture-head") {
		t.Fatal("lost uncertain publication")
	}
	call(n, 503)
	claim(pending, true)
	stop(daemon)
	daemon = start()
	claim(pending, false)
	if v := call(nil, 200); v == nil || v.Acknowledged || v.ID != pending.ID {
		t.Fatal("announcement acknowledged a hold")
	}
	if receipt := call(pending, 200); receipt == nil || !receipt.Acknowledged || receipt.ID != pending.ID {
		t.Fatal("lost receipt")
	}
	stop(daemon)
	daemon = start()
	if current := call(nil, 200); current == nil || current.Trial == nil || *current.Trial != *pending.Trial || current.ID != pending.ID || !current.Acknowledged {
		t.Fatal("publication acknowledgment changed after restart")
	}
	must(os.Chmod(pin, 0660))
	call(nil, 503)
	stop(gui)
	stop(daemon)
}

// The parent fixture supplies distinct accounts in a networkless container.
func TestRunSocketChild(t *testing.T) {
	if os.Args[0] != "/fixture/check" || os.Getgid() != 65532 {
		t.Skip("disposable child only")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	ep, err := operator.OpenNoticeEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	b := ep.Binding()
	if os.Getuid() == int(b.ServiceUID) {
		root, err := privateInstallRoot(reviewHome)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		target := runTarget{Pull: contracts.ReviewPullIdentity{Scope: b.Scope, PullID: 12, PullNumber: 1, Base: controlDigest("base"), Head: controlDigest("head")}, Installation: b.Installation, Run: controlDigest("run"), Policy: b.Revision, Grant: controlDigest("grant"), Evidence: controlDigest("proof"), Operator: b.OperatorUID, Expires: time.Now().UTC().Add(time.Hour)}
		if err := initializeRunRecord(root, target); err != nil {
			t.Fatal(err)
		}
		r := runControls{root, target, func(context.Context, runTarget) error { return nil }}
		finished := make(chan struct{})
		stop, err := ep.StartRunControl(ctx, func(ctx context.Context, uid uint32, q operator.RunCommand) (operator.RunView, error) {
			v, err := r.handleCommand(ctx, uid, q)
			if err == nil && v.State == "stopped" {
				close(finished)
			}
			return v, err
		}, cancel)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-finished:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		return
	}
	v, err := ep.ControlRun(ctx, operator.RunCommand{})
	if err != nil || v.State != "running" {
		t.Fatal(err, v)
	}
	for i, action := range []string{"pause", "resume", "stop"} {
		q := operator.RunCommand{Target: v.Target, Sequence: i, Request: controlDigest(action), Action: action}
		v, err = ep.ControlRun(ctx, q)
		if err != nil || v.Sequence != i+1 {
			t.Fatal(action, err, v)
		}
		if i == 0 {
			if repeat, err := ep.ControlRun(ctx, q); err != nil || repeat != v {
				t.Fatal(err, repeat)
			}
		}
	}
}

func TestInterruptedPublicationChild(t *testing.T) {
	if os.Args[0] != "/fixture/check" || os.Getgid() != 65532 || os.Getuid() != 65533 {
		t.Skip("disposable child only")
	}
	var fs unix.Statfs_t
	if unix.Statfs("/Library", &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		t.Fatal("requires private tmpfs")
	}
	ep, err := operator.OpenNoticeEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	b := ep.Binding()
	a := trialAdmission{Issue: 60, Base: controlDigest("fixture-base"), At: time.Now().UTC(), Revision: b.Revision}
	j := trialJournal{dir: filepath.Join(reviewHome, "trial-8-60"), output: io.Discard}
	if err := os.Mkdir(j.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := j.record("admitted", a); err != nil {
		t.Fatal(err)
	}
	lease, err := indexTrial(reviewHome, b, 8, a)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	target := runTarget{Pull: contracts.ReviewPullIdentity{Scope: b.Scope, PullID: 121, PullNumber: 5, Base: a.Base, Head: controlDigest("fixture-head")}, Installation: b.Installation, Run: controlDigest("run"), Policy: b.Revision, Grant: controlDigest("grant"), Evidence: controlDigest("proof"), Operator: b.OperatorUID, Expires: time.Now().UTC().Add(time.Hour)}
	if err := j.record("opened", target.Pull); err != nil {
		t.Fatal(err)
	}
	if err := initializeRunRecord(root, target); err != nil {
		t.Fatal(err)
	}
	r := runControls{root, target, func(context.Context, runTarget) error { return nil }}
	err = r.perform(t.Context(), "code", func() error { return nil }, func() (string, error) {
		_, _ = os.Stdout.WriteString("reserved\n")
		time.Sleep(10 * time.Second)
		return "", errRunHold
	})
	t.Fatal("child should have exited during the write", err)
}
