//go:build integration

package integration

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
)

func TestOperatorWorkView(t *testing.T) {
	operatorWorkView(t, "separate", false)
}

func TestInstalledRedactedExportPair(t *testing.T) {
	for _, layout := range []string{"shared", "separate"} {
		t.Run(layout, func(t *testing.T) { operatorWorkView(t, layout, true) })
	}
}

func operatorWorkView(t *testing.T, layout string, installed bool) {
	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	factory := filepath.Join(work, "factory")
	daemon := filepath.Join(work, "factoryd")
	for _, binary := range []string{factory, daemon} {
		command(t, repo, "go", "build", "-o", binary, "./cmd/"+filepath.Base(binary))
	}
	var instance control.Installation
	if installed {
		private := filepath.Join(work, "installation")
		if err := os.Mkdir(private, 0o700); err != nil {
			t.Fatal(err)
		}
		instance = decode[control.Installation](t, command(t, work, factory, "install", "--root", private, "--factoryd", daemon))
		factory, daemon = instance.Factory, instance.FactoryD
		if layout == "separate" {
			t.Run("release-settings-restart", func(t *testing.T) { verifyReleaseSettingsRestart(t, factory) })
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	ports := chooseTemporalFixturePorts(t)
	port := ports.grpc
	address := net.JoinHostPort("127.0.0.1", port)
	startTemporal(t, ctx, repo, filepath.Join(work, "temporal"), ports)
	dial(t, ctx, address)
	command(t, work, "temporal", "--disable-config-env", "--disable-config-file", "--address", address,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())
	targets := decode[fixture.Pair](t, command(t, work, factory, "fixture", "--dir", filepath.Join(work, "sources"),
		"--object-format", "sha256", "--project-mode", layout, "--port", port))
	a, b := targets.Repositories[0], targets.Repositories[1]
	manifest := read[contracts.Manifest](t, a.Manifest)
	manifest.Message = "Synthetic private prompt marker for export"
	manifest.SourceURI = "https://example.invalid/private-source-marker"
	write(t, a.Manifest, manifest)
	dir, err := os.MkdirTemp("/tmp", "factory-view-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockets := []string{filepath.Join(dir, "a.sock"), filepath.Join(dir, "b.sock")}
	online := func(socket string) {
		t.Helper()
		until(t, ctx, 10*time.Second, "owner socket to appear", func() bool {
			info, err := os.Lstat(socket)
			return err == nil && info.Mode()&os.ModeSocket != 0 && info.Mode().Perm() == 0o600
		})
	}
	submit := func(target fixture.Target) contracts.Admission {
		t.Helper()
		return decode[contracts.Admission](t, command(t, work, factory, "submit", "--enrollment", target.Enrollment,
			"--receipt", target.Receipt, "--manifest", target.Manifest))
	}
	list := func(socket string, flags ...string) contracts.OperatorWorkPage {
		t.Helper()
		return decode[contracts.OperatorWorkPage](t, command(t, work, factory, append([]string{"operator", "list", "--socket", socket}, flags...)...))
	}
	pollers := make([]*process, 2)
	for i, target := range targets.Repositories {
		command(t, work, factory, "enroll", "--enrollment", target.Enrollment, "--receipt", target.Receipt)
		receipt := read[contracts.EnrollmentReceipt](t, target.Receipt)
		if installed && (receipt.InstallationID == "" || receipt.InstallationID != instance.ID) {
			t.Fatal("fixture lost installed registration")
		}
		pollers[i] = start(t, ctx, work, daemon, "--enrollment", target.Enrollment,
			"--operator-socket", sockets[i], "--operator-receipt", target.Receipt)
		online(sockets[i])
		if page := list(sockets[i]); len(page.Items) != 0 {
			t.Fatalf("new enrollment returned existing work: %+v", page)
		}
	}
	foreignSocket := filepath.Join(dir, "foreign.sock")
	if _, err := invoke(ctx, work, daemon, "--enrollment", b.Enrollment,
		"--operator-socket", foreignSocket, "--operator-receipt", a.Receipt); err == nil {
		t.Fatal("daemon accepted a foreign enrollment receipt")
	}
	if _, err := os.Lstat(foreignSocket); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("daemon exposed a socket under a foreign receipt")
	}
	export := func(socket string, target fixture.Target, runID string) []string {
		return []string{"operator", "export", "--socket", socket, "--manifest", target.Manifest, "--run-id", runID}
	}
	first := submit(a)
	active := list(sockets[0])
	if len(active.Items) != 1 || active.Items[0].Run != first.Run || active.Items[0].State != "running" {
		t.Fatalf("expected one exact running admission: %+v", active)
	}
	if empty := list(sockets[1]); len(empty.Items) != 0 || empty.Scope == active.Scope {
		t.Fatalf("peer with no admitted work exposed foreign work: %+v", empty)
	}
	reject(t, work, contracts.CodeEvidenceLost, factory, export(sockets[0], a, first.Run.RunID)...)
	second := submit(b)
	if first.TaskID != second.TaskID || first.SubmissionID != second.SubmissionID || first.Run == second.Run {
		t.Fatal("the fixture did not exercise colliding local identities")
	}
	reject(t, work, contracts.CodeInvalid, factory, "operator", "list", "--socket", sockets[0], "--manifest", b.Manifest)
	reject(t, work, contracts.CodeConflict, factory, "operator", "status", "--socket", sockets[0], "--manifest", a.Manifest,
		"--run-id", second.Run.RunID)
	reject(t, work, contracts.CodeConflict, factory, "operator", "status", "--socket", sockets[1], "--manifest", b.Manifest,
		"--run-id", first.Run.RunID)
	for i, admitted := range []contracts.Admission{first, second} {
		until(t, ctx, 20*time.Second, "one matching terminal work item", func() bool {
			page := list(sockets[i])
			if len(page.Items) != 1 || page.Scope != admitted.Scope || page.EpochID != admitted.EpochID || page.Items[0].Run != admitted.Run {
				t.Fatalf("socket returned foreign or missing admission: %+v", page)
			}
			item := page.Items[0]
			return item.State == "succeeded" && contracts.IsDigest(item.ArtifactSHA256) &&
				item.RequestSHA256 == admitted.RequestDigest && len(item.PermittedNextActions) == 0
		})
		if trailing := list(sockets[i], "--after", admitted.SubmissionID); len(trailing.Items) != 0 {
			t.Fatalf("cursor repeated a known row: %+v", trailing)
		}
	}
	reject(t, work, contracts.CodeConflict, factory, export(sockets[0], b, second.Run.RunID)...)
	reject(t, work, contracts.CodeConflict, factory, export(sockets[0], a, second.Run.RunID)...)
	reject(t, work, contracts.CodeConflict, factory, export(sockets[1], a, first.Run.RunID)...)
	reject(t, work, contracts.CodeConflict, factory, export(sockets[1], b, first.Run.RunID)...)
	peer := decode[contracts.EvidenceExport](t, command(t, work, factory, export(sockets[1], b, second.Run.RunID)...))
	if peer.Scope != second.Scope || peer.Run != second.Run || (first.Scope.ProjectID == second.Scope.ProjectID) != (layout == "shared") {
		t.Fatal("peer did not retain its own exact export in the selected project layout")
	}
	raw := command(t, work, factory, "evidence", "--enrollment", a.Enrollment, "--manifest", a.Manifest, "--receipt", a.Receipt)
	if !strings.Contains(string(raw), manifest.Message) {
		t.Fatal("private evidence command did not retain the original task message")
	}
	rendered := command(t, work, factory, export(sockets[0], a, first.Run.RunID)...)
	for _, private := range []string{manifest.Message, manifest.SourceURI, work, second.Scope.RepositoryID, first.RequestDigest} {
		if strings.Contains(string(rendered), private) {
			t.Fatalf("export exposed a private or peer value: %s", rendered)
		}
	}
	out := decode[contracts.EvidenceExport](t, rendered)
	if !out.CheckFor(manifest, first.Run.RunID) || out.Delivery != nil {
		t.Fatalf("export omitted the exact fixture identity: %+v", out)
	}
	verifyOperatorGUI(t, ctx, factory, sockets, []contracts.Admission{first, second},
		[]string{a.Manifest, b.Manifest}, []contracts.EvidenceExport{out, peer},
		[]string{manifest.Message, manifest.SourceURI, work})
	terminal := decode[contracts.Admission](t, command(t, work, factory, "operator", "status", "--socket", sockets[0],
		"--manifest", a.Manifest, "--run-id", first.Run.RunID))
	if terminal.Artifact == nil || terminal.Artifact.SHA256 != out.EvidenceSHA256 {
		t.Fatal("export digest differs from the verified fixture receipt")
	}
	store := read[contracts.Enrollment](t, a.Enrollment).EvidenceRoot
	path := filepath.Join(store, filepath.FromSlash(terminal.Artifact.RelativePath))
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("synthetic changed evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	reject(t, work, contracts.CodeEvidenceLost, factory, export(sockets[0], a, first.Run.RunID)...)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	pollers[0].stop(t, syscall.SIGTERM)
	pollers[0] = start(t, ctx, work, daemon, "--enrollment", a.Enrollment,
		"--operator-socket", sockets[0], "--operator-receipt", a.Receipt)
	online(sockets[0])
	restored := list(sockets[0])
	if len(restored.Items) != 1 || restored.Items[0].Run != first.Run || restored.Items[0].State != "succeeded" {
		t.Fatalf("restart did not replay the same ledger: %+v", restored)
	}
}

func verifyOperatorGUI(t *testing.T, ctx context.Context, factory string, sockets []string, admissions []contracts.Admission,
	manifests []string, exports []contracts.EvidenceExport, private []string) {
	t.Helper()
	link, token, stopConsole := startOperatorConsole(t, ctx, factory, "--socket", sockets[0], "--socket", sockets[1],
		"--evidence-manifest", manifests[0], "--evidence-manifest", manifests[1])
	defer stopConsole()
	link.Path = "/api/work"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, link.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Transport: &http.Transport{}, Timeout: 8 * time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var report struct {
		Mode    string
		Sources []struct {
			Scope contracts.Scope
			Runs  []contracts.OperatorWork
			Error string
		}
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&report) != nil ||
		report.Mode != "live" || len(report.Sources) != len(admissions) {
		t.Fatalf("GUI did not load both enrolled sources: status %d", response.StatusCode)
	}
	for i, source := range report.Sources {
		if source.Error != "" || len(source.Runs) != 1 || source.Scope != admissions[i].Scope ||
			source.Runs[0].Run != admissions[i].Run || source.Runs[0].State != "succeeded" {
			t.Fatalf("GUI mixed run identities across operator sockets: %+v", source)
		}
	}
	readExport := func(index, source int, artifact string, authenticated bool, want int) []byte {
		t.Helper()
		admission := admissions[index]
		exportURL := *link
		exportURL.Path = "/api/work/export"
		exportURL.RawQuery = url.Values{"source": {strconv.Itoa(source)}, "request": {admission.RequestDigest},
			"run": {admission.Run.RunID}, "artifact": {artifact}}.Encode()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, exportURL.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if authenticated {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != want ||
			(response.Header.Get("Content-Disposition") != "") != (want == http.StatusOK) {
			t.Fatalf("GUI export returned status %d, want %d, read error: %v", response.StatusCode, want, err)
		}
		for _, value := range append(append([]string{}, private...), admissions[1-index].Scope.RepositoryID, admission.RequestDigest) {
			if strings.Contains(string(body), value) {
				t.Fatal("GUI export included a private or foreign value")
			}
		}
		return body
	}
	for i, expected := range exports {
		readExport(i, i+1, expected.EvidenceSHA256, false, http.StatusUnauthorized)
		readExport(i, 2-i, expected.EvidenceSHA256, true, http.StatusConflict)
		readExport(i, i+1, exports[1-i].EvidenceSHA256, true, http.StatusConflict)
		if got := decode[contracts.EvidenceExport](t, readExport(i, i+1, expected.EvidenceSHA256, true, http.StatusOK)); got != expected {
			t.Fatal("GUI export does not match the CLI record")
		}
	}
}

func startOperatorConsole(t *testing.T, ctx context.Context, factory string, args ...string) (*url.URL, string, func()) {
	t.Helper()
	cmd := exec.CommandContext(ctx, factory, append([]string{"gui"}, args...)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		_, _ = io.Copy(io.Discard, stdout)
		if err := cmd.Wait(); err != nil {
			t.Errorf("GUI did not shut down on signal: %v", err)
		}
	})
	t.Cleanup(stop)
	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	code, codeErr := reader.ReadString('\n')
	link, parseErr := url.Parse(strings.TrimSpace(strings.TrimPrefix(line, "Factory console: ")))
	token := strings.TrimSpace(strings.TrimPrefix(code, "Access code: "))
	if err != nil || codeErr != nil || parseErr != nil || link.Scheme != "http" || link.Hostname() != "127.0.0.1" ||
		link.Fragment != "" || link.RawQuery != "" || len(token) != 43 {
		t.Fatal("GUI did not start a loopback session with a separate access code")
	}
	return link, token, stop
}
