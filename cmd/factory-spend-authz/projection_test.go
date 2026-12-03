package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestMain(m *testing.M) {
	if os.Getenv("FACTORY_SPEND_CLI_TEST") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestPublicTaskProjectionCLIFormats(t *testing.T) {
	path := writeProjectionInput(t, projectionInput(t))
	// Captured with the public-task-projection command at the preceding commit.
	const legacy = `{"binding":{"task_sha256":"4f680154f55f8ba78399033b3c2b0b36518212085fb47142851aaa41f825cbe3","prompt_sha256":"9f8d9d66f6f32939ccf10b0489e0eba61cfc7e7539d35af95fa45855d5660366"},"request_sha256":"cc9f8cf50f34e47657134ad24e6c9d46b48395980e9b32614bd82d302b3880cc"}` + "\n"
	for name, args := range map[string][]string{"default": nil, "explicit proof": {"--format", "proof"}} {
		t.Run(name, func(t *testing.T) {
			out, stderr, err := projectionCommand(t, path, args...)
			if err != nil || len(stderr) != 0 || string(out) != legacy {
				t.Fatalf("legacy proof changed: stdout %q, stderr %q, error %v", out, stderr, err)
			}
		})
	}
	for _, tc := range []struct {
		format string
		digest string
		fields int
	}{
		{"generation", "cc9f8cf50f34e47657134ad24e6c9d46b48395980e9b32614bd82d302b3880cc", 9},
		{"input-tokens", "11f4df7f4f8f16c2cac4fe67439702590a361c816fecd40a5c117b8348c1c002", 5},
	} {
		t.Run(tc.format, func(t *testing.T) {
			out, stderr, err := projectionCommand(t, path, "--format", tc.format)
			var body map[string]any
			if err != nil || len(stderr) != 0 || json.Unmarshal(out, &body) != nil || len(body) != tc.fields ||
				!bytes.Contains(out, []byte("<reviewed>")) || contracts.SHA256(out) != tc.digest || bytes.HasSuffix(out, []byte("\n")) {
				t.Fatalf("wrong canonical body: stdout %q, stderr %q, error %v", out, stderr, err)
			}
			tools, ok := body["tools"].([]any)
			if !ok || len(tools) != 0 || body["model"] != contracts.CodexSmokeModel ||
				body["tool_choice"] != "none" || body["parallel_tool_calls"] != false {
				t.Fatalf("unexpected shared projection fields: %v", body)
			}
			if tc.format == "generation" && (body["max_output_tokens"] != float64(contracts.ReviewedOutputTokenLimit) ||
				body["store"] != false || body["stream"] != true || body["service_tier"] != "default") {
				t.Fatalf("unexpected generation limits: %v", body)
			}
		})
	}
}

func TestPublicTaskProjectionCLIRefusesInvalidInputWithoutOutput(t *testing.T) {
	const marker = "private-input-marker"
	valid := projectionInput(t)
	badSource := bytes.Replace(valid, []byte(`,"preimage":"print(`), []byte(`,"preimage":"`+marker+`print(`), 1)
	if bytes.Equal(badSource, valid) {
		t.Fatal("expected source replacement")
	}
	// Append the private marker as an unknown key to exercise redacted decode errors.
	badJSON := strings.TrimSuffix(string(valid), "}") + `,"` + marker + `":true}`
	for _, tc := range []struct {
		name string
		data []byte
		args []string
	}{
		{name: "invalid format", data: valid, args: []string{"--format", marker}},
		{name: "unexpected flag", data: valid, args: []string{"--" + marker}},
		{name: "spend state", data: valid, args: []string{"--format", "generation", "--state", marker}},
		{name: "altered proof preimage", data: badSource},
		{name: "altered generation preimage", data: badSource, args: []string{"--format", "generation"}},
		{name: "altered count preimage", data: badSource, args: []string{"--format", "input-tokens"}},
		{name: "unexpected JSON field", data: []byte(badJSON), args: []string{"--format", "input-tokens"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeProjectionInput(t, tc.data)
			out, stderr, err := projectionCommand(t, path, tc.args...)
			if err == nil || len(out) != 0 || len(stderr) == 0 || bytes.Contains(stderr, []byte(marker)) {
				t.Fatalf("invalid projection was not redacted: stdout %q, stderr %q, error %v", out, stderr, err)
			}
		})
	}
}

func projectionInput(t *testing.T) []byte {
	t.Helper()
	const source = "print(\"<reviewed>\")\n"
	data, err := json.Marshal(contracts.PublicTaskInput{Preimage: source, Task: contracts.PublicFileTask{
		SchemaVersion: contracts.Version, File: "hours.py", PreimageSHA256: contracts.SHA256([]byte(source)),
		Instructions: "Return <reviewed> & bounded output.", CheckSHA256: contracts.SHA256([]byte("check definition")),
	}})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeProjectionInput(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "input.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func projectionCommand(t *testing.T, path string, args ...string) ([]byte, []byte, error) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), binary, append([]string{"public-task-projection", "--input", path}, args...)...)
	cmd.Env = []string{"FACTORY_SPEND_CLI_TEST=1", "HOME=" + filepath.Dir(path)}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}
