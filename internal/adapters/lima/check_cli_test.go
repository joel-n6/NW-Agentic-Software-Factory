package lima

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPythonCheckSeparatesExpectationsAndObservations(t *testing.T) {
	check := &contracts.PythonCLICheck{
		SchemaVersion: contracts.Version, File: "tools/standalone.py",
		Cases: []contracts.PythonCLICase{
			{Args: []string{"--convert"}, Stdin: "5\n", ExpectedStdout: "private-reference\n"},
			{Args: []string{"--convert"}, Stdin: "invalid\n", ExpectedExit: 2},
		},
	}
	recipe, err := renderPythonCheck(check, guestRecipe)
	if err != nil {
		t.Fatal(err)
	}
	pin, _ := check.Digest()
	payload := strings.SplitN(strings.SplitN(recipe, "candidate_check_inputs_b64=", 2)[1], "\n", 2)[0]
	input, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil || !strings.Contains(string(input), "/fixture/program/tools/standalone.py") ||
		!strings.Contains(string(input), "--convert") || !strings.Contains(recipe, pin) ||
		strings.Contains(string(input), "expected") || strings.Contains(recipe, "private-reference") {
		t.Fatalf("unexpected check projection: %s (%v)", input, err)
	}
	if got := (Runner{}).ExpectedCandidateCheckSHA256(); got != CandidateCheckSHA256() {
		t.Fatal("legacy check digest changed")
	}
	if got := (Runner{PythonCheck: check}).ExpectedCandidateCheckSHA256(); got != pin {
		t.Fatal("configured check digest is unavailable")
	}

	correct := base64.StdEncoding.EncodeToString([]byte("private-reference\n"))
	for _, example := range []struct {
		name, frame string
		pass, valid bool
	}{
		{"exact output and exits", `[{"exit":0,"stdout":"` + correct + `"},{"exit":2,"stdout":""}]`, true, true},
		{"wrong exit", `[{"exit":0,"stdout":"` + correct + `"},{"exit":0,"stdout":""}]`, false, true},
		{"wrong output", `[{"exit":0,"stdout":"eAo="},{"exit":2,"stdout":""}]`, false, true},
		{"claimed verdict", `{"verdict":"passed"}`, false, false},
		{"missing exit", `[{"stdout":"` + correct + `"},{"exit":2,"stdout":""}]`, false, false},
		{"duplicate result", `[{"exit":0,"stdout":"","stdout":"` + correct + `"},{"exit":2,"stdout":""}]`, false, false},
	} {
		t.Run(example.name, func(t *testing.T) {
			passed, err := matchesPythonCheck([]byte(example.frame), check)
			if passed != example.pass || (err == nil) != example.valid {
				t.Fatalf("unexpected observation classification: pass %v, err %v", passed, err)
			}
		})
	}
}
