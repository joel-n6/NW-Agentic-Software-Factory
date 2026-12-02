package beads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReadsKeepCollidingIDsScoped(t *testing.T) {
	a, b := testSource(t, "a", 43210), testSource(t, "b", 43211)
	cfg := Config{Version, "/tmp/bd", []Source{a, b}}
	sources, err := validateConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	intake := Intake{sources: sources, call: func(_ context.Context, source Source, args ...string) ([]byte, error) {
		seen = append(seen, source.BeadsProjectID+":"+args[0])
		if args[0] == "show" && !slices.Equal(args, []string{"show", "--id", "lab-42"}) {
			t.Fatalf("show did not use an explicit ID: %v", args)
		}
		if args[0] == "ready" && !slices.Equal(args, []string{"ready", "--unassigned", "--limit", "32", "--brief"}) {
			t.Fatalf("ready did not use its bounded qualified shape: %v", args)
		}
		return response(source, args)
	}}

	gotA, err := intake.Ready(t.Context(), a.Scope)
	if err != nil {
		t.Fatal(err)
	}
	gotB, err := intake.Show(t.Context(), b.Scope, "lab-42")
	if err != nil {
		t.Fatal(err)
	}
	if len(gotA.Issues) != 1 || len(gotB.Issues) != 1 || gotA.Issues[0].ID != gotB.Issues[0].ID ||
		gotA.Scope != a.Scope || gotB.Scope != b.Scope || gotA.Issues[0].Title == gotB.Issues[0].Title ||
		gotA.Mode != "read-only" || gotB.Mode != "read-only" {
		t.Fatalf("source mapping crossed colliding IDs: %+v %+v", gotA, gotB)
	}

	_, err = intake.Ready(t.Context(), testSource(t, "other", 43212).Scope)
	expectError(t, err, contracts.CodeInvalid)
	_, err = intake.Show(t.Context(), a.Scope, "--claim")
	expectError(t, err, contracts.CodeInvalid)
	want := []string{"workspace-a:dolt", "workspace-a:sql", "workspace-a:info", "workspace-a:ready",
		"workspace-b:dolt", "workspace-b:sql", "workspace-b:info", "workspace-b:show"}
	if !slices.Equal(seen, want) {
		t.Fatalf("unexpected local commands or route: %v", seen)
	}
}

func TestEndpointAndSchemaDriftPreventIssueReads(t *testing.T) {
	source := testSource(t, "a", 43210)
	for _, tc := range []struct {
		name string
		verb string
		body string
	}{
		{"different port", "dolt", `{"schema_version":1,"backend":"dolt","database":"lab","host":"127.0.0.1","port":43211,"user":"root","embedded":false,"shared_server":false,"tls":false,"connection_ok":true}`},
		{"missing route field", "dolt", `{"schema_version":1,"backend":"dolt","database":"lab","host":"127.0.0.1","port":43210,"user":"root","embedded":false,"connection_ok":true}`},
		{"other database", "sql", `[{"database_name":"old","dolt_version":"2.7.3"}]`},
		{"old Dolt", "sql", `[{"database_name":"lab","dolt_version":"2.2.0"}]`},
		{"unknown schema marker", "info", `{"schema_version":1,"mode":"direct","schema":{"schema_version":"unknown"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			intake := Intake{sources: map[contracts.Scope]Source{source.Scope: source}, call: func(_ context.Context, s Source, args ...string) ([]byte, error) {
				if args[0] == "ready" || args[0] == "show" {
					t.Fatal("read issue rows with an unqualified route")
				}
				if args[0] == tc.verb {
					return []byte(tc.body), nil
				}
				return response(s, args)
			}}
			_, err := intake.Ready(t.Context(), source.Scope)
			expectError(t, err, contracts.CodeConflict)
		})
	}
}

func TestRejectUnmatchedOrForeignIssueResponses(t *testing.T) {
	source := testSource(t, "a", 43210)
	for _, tc := range []struct {
		name   string
		id     string
		result string
	}{
		{"prefix matched another bead", "lab-42", `[{"id":"lab-42x","status":"open","updated_at":"2026-12-01T00:00:00Z"}]`},
		{"readiness offered a human claim", "", `[{"id":"lab-42","status":"open","assignee":"human","updated_at":"2026-12-01T00:00:00Z"}]`},
		{"readiness offered in-progress work", "", `[{"id":"lab-42","status":"in_progress","updated_at":"2026-12-01T00:00:00Z"}]`},
		{"multiple exact matches", "lab-42", `[{"id":"lab-42"},{"id":"lab-42"}]`},
		{"unexpected trailing JSON", "lab-42", `[{"id":"lab-42","status":"open","updated_at":"2026-12-01T00:00:00Z"}] {}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			intake := Intake{sources: map[contracts.Scope]Source{source.Scope: source}, call: func(_ context.Context, s Source, args ...string) ([]byte, error) {
				if args[0] == "ready" || args[0] == "show" {
					return []byte(tc.result), nil
				}
				return response(s, args)
			}}
			_, err := intake.read(t.Context(), source.Scope, tc.id)
			expectError(t, err, contracts.CodeConflict)
		})
	}
}

func TestReadCommandStripsAmbientStateAndRefusesRoutingFiles(t *testing.T) {
	source := testSource(t, "a", 43210)
	dir := filepath.Join(source.Workspace, ".beads")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("metadata.json", fmt.Sprintf(`{"database":"dolt","backend":"dolt","dolt_mode":"server","dolt_server_host":"127.0.0.1","dolt_server_port":%d,"dolt_database":"lab","project_id":"%s"}`, source.Port, source.BeadsProjectID))
	write("config.yaml", "# Fresh workspace\n")
	write("dolt-server.port", "43210")
	executable := filepath.Join(t.TempDir(), "check-read.sh")
	script := `#!/bin/sh
case "$1 $2 $3 $4 $5" in
  '--readonly --sandbox --json --no-color ready') ;;
  *) exit 1 ;;
esac
[ -z "${BEADS_DOLT_PASSWORD+x}" ] &&
[ "$BEADS_DOLT_AUTO_START" = "0" ] &&
[ "$BD_NO_HOOKS" = "1" ] &&
[ "$BEADS_DOLT_SERVER_HOST" = "127.0.0.1" ] &&
[ "$BEADS_DOLT_SERVER_PORT" = "43210" ] &&
printf '[]'
`
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEADS_DOLT_PASSWORD", "ambient-fixture-only")
	t.Setenv("BEADS_DOLT_SERVER_HOST", "different-fixture.invalid")
	reader := cliReader(executable, func(string) error { return nil })
	got, err := reader(t.Context(), source, "ready")
	if err != nil || string(got) != "[]" {
		t.Fatalf("strict read command environment failed: %v", err)
	}

	for _, file := range []string{".env", "redirect", "routes.jsonl"} {
		t.Run(file, func(t *testing.T) {
			write(file, "unsupported")
			defer os.Remove(filepath.Join(dir, file))
			_, err := reader(t.Context(), source, "ready")
			expectError(t, err, contracts.CodeConflict)
		})
	}
	write("dolt-server.port", "43211")
	_, err = reader(t.Context(), source, "ready")
	expectError(t, err, contracts.CodeConflict)
	write("dolt-server.port", "43210")
	write("config.yaml", "dolt:\n  database: other\n")
	_, err = reader(t.Context(), source, "ready")
	expectError(t, err, contracts.CodeConflict)
}

func TestBeadsProjectionRejectsAmbiguity(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      string
		wantError bool
	}{
		{"duplicate routing field", `[{"id":"lab-42","id":"lab-43"}]`, true},
		{"escaped duplicate", `[{"id":"lab-42","\u0069d":"lab-43"}]`, true},
		{"same optional field with different case", `[{"id":"lab-42","assignee":"human","Assignee":""}]`, true},
		{"aliased optional field alone", `[{"id":"lab-42","Assignee":"human"}]`, true},
		{"non-ASCII case alias", `[{"id":"lab-42","aſſignee":"human"}]`, true},
		{"invalid UTF-8 in text", "[{\"id\":\"lab-42\",\"title\":\"\xff\"}]", true},
		{"invalid UTF-8 in ignored data", "[{\"id\":\"lab-42\",\"other\":\"\xff\"}]", true},
		{"irrelevant upstream fields", `[{"id":"lab-42","otherData":{"Title":"nested metadata"}}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var issues []Issue
			err := parse([]byte(tc.body), &issues)
			if tc.wantError {
				expectError(t, err, contracts.CodeUnknown)
			} else if err != nil || len(issues) != 1 || issues[0].ID != "lab-42" {
				t.Fatalf("failed to decode qualified projection: %+v, %v", issues, err)
			}
		})
	}
}

func TestQualifiedBeadsReplacementRefusedAfterOpen(t *testing.T) {
	path := os.Getenv("FACTORY_BEADS_TEST_BINARY")
	if path == "" {
		t.Skip("run the disposable Beads qualification script to test actual binary replacement")
	}
	if err := qualifyExecutable(path); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	source := testSource(t, "drift", 43210)
	dir := filepath.Join(source.Workspace, ".beads")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("metadata.json", fmt.Sprintf(`{"database":"dolt","backend":"dolt","dolt_mode":"server","dolt_server_host":"127.0.0.1","dolt_server_port":%d,"dolt_database":"lab","project_id":"%s"}`, source.Port, source.BeadsProjectID))
	write("config.yaml", "# Fresh workspace\n")
	write("dolt-server.port", "43210")

	executable := filepath.Join(source.Workspace, "bd")
	if err := os.WriteFile(executable, file, 0700); err != nil {
		t.Fatal(err)
	}
	intake, err := Open(Config{Version, executable, []Source{source}})
	if err != nil {
		t.Fatal(err)
	}
	replacement := []byte("#!/bin/sh\n: > replacement-ran\n")
	if err := os.WriteFile(executable, replacement, 0700); err != nil {
		t.Fatal(err)
	}
	_, err = intake.Ready(t.Context(), source.Scope)
	expectError(t, err, contracts.CodeConflict)
	if _, err := os.Stat(filepath.Join(source.Workspace, "replacement-ran")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replacement Beads executable ran or could not be checked: %v", err)
	}
}

func TestConfigRejectsSharedSourceRoutes(t *testing.T) {
	a, b := testSource(t, "a", 43210), testSource(t, "b", 43210)
	_, err := validateConfig(Config{Version, "/tmp/bd", []Source{a, b}})
	expectError(t, err, contracts.CodeConflict)
}

func testSource(t *testing.T, name string, port int) Source {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return Source{Scope: contracts.Scope{ProjectID: "p", RepositoryID: "repo-" + name, SourceID: "beads"}, Workspace: root,
		BeadsProjectID: "workspace-" + name, Port: port, Database: "lab"}
}

func response(source Source, args []string) ([]byte, error) {
	switch args[0] {
	case "dolt":
		return fmt.Appendf(nil, `{"schema_version":1,"backend":"dolt","database":"lab","host":"127.0.0.1","port":%d,"user":"root","embedded":false,"shared_server":false,"tls":false,"connection_ok":true}`, source.Port), nil
	case "sql":
		if !slices.Equal(args, []string{"sql", "SELECT DATABASE() AS database_name, DOLT_VERSION() AS dolt_version"}) {
			return nil, fmt.Errorf("unexpected SQL probe: %v", args)
		}
		return []byte(`[{"database_name":"lab","dolt_version":"2.7.3"}]`), nil
	case "info":
		return []byte(`{"schema_version":1,"mode":"direct","schema":{"schema_version":"1.3.4"}}`), nil
	case "ready", "show":
		return json.Marshal([]map[string]any{
			{"id": "lab-42", "status": "open", "title": source.BeadsProjectID, "updated_at": "2026-12-01T00:00:00Z"},
		})
	default:
		return nil, fmt.Errorf("unexpected argument %s", args[0])
	}
}

func expectError(t *testing.T, err error, code string) {
	t.Helper()
	var coded *contracts.Error
	if !errors.As(err, &coded) || coded.Code != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
}
