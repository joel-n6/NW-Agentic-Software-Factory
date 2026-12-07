package lima

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestDriverGuardPreservesRecoveryAndValidatesSize(t *testing.T) {
	check := &contracts.PythonCLICheck{SchemaVersion: contracts.Version, File: "tools/standalone.py", Driver: "print(1)\n", Cases: []contracts.PythonCLICase{{}}}
	recipe, err := renderPythonCheck(check, guestRecipe)
	if err != nil {
		t.Fatal(err)
	}
	transport := transport{home: "/test/guest", instance: "guest", binaryDigest: strings.Repeat("a", 64), recipe: recipe, pythonCheck: check}
	transport.id = transport.recipeRunnerID(recipe)
	legacy := strings.Replace(recipe, boundedPythonPayloadGuard, legacyPythonPayloadGuard, 1)
	legacyID := transport.recipeRunnerID(legacy)
	// Captured from the protected base revision with this exact fixture. Keep
	// the historical ID independent of the new recovery helper's calculation.
	if legacyID != "lima-9e17b51e71fa42bd0a9171c0bc45e2c8" ||
		contracts.SHA256([]byte(legacy)) != "88bd43fa71fe34d3740e582a0ca1106d8e6edced6945e9787c246980eab8aa8d" {
		t.Fatal("pre-change driver identity or recipe drifted")
	}
	if got := transport.recoverVerifierLaunch("start", legacyID); got.id != transport.id {
		t.Fatal("a new start selected the legacy recipe")
	}
	for _, op := range []string{"observe", "stop"} {
		if got := transport.recoverVerifierLaunch(op, legacyID); got.id != legacyID || got.recipe != legacy {
			t.Fatalf("%s did not recover the legacy recipe", op)
		}
		if got := transport.recoverVerifierLaunch(op, "unrelated"); got.id != transport.id {
			t.Fatalf("%s accepted an unrelated runner", op)
		}
	}
	_, after, ok := strings.Cut(recipe, "if [[ $verification = true ]]; then\n")
	guard, _, end := strings.Cut(after, "    check_root=$record/work\n")
	if !ok || !end || strings.Contains(guard, legacyPythonPayloadGuard) {
		t.Fatal("rendered driver recipe does not contain only the bounded payload guard")
	}
	// Point the executable check at the current Bash for this shell-only test.
	guard = strings.Replace(guard, "/usr/bin/python3.12", `"$BASH"`, 1)
	for _, tc := range []struct {
		value string
		want  string
	}{
		{strings.Repeat("A", 10924), "accepted"},
		{"", "rejected"},
		{strings.Repeat("A", 10925), "rejected"},
		{"text-with-hyphen", "rejected"},
	} {
		cmd := exec.CommandContext(t.Context(), "bash", "-c", "unknown() { printf rejected; exit; }; candidate_check_payload=$1\n"+guard+"\nprintf accepted", "guard", tc.value)
		got, err := cmd.CombinedOutput()
		if err != nil || string(got) != tc.want {
			t.Fatalf("payload length %d: got %q (%v), want %q", len(tc.value), got, err, tc.want)
		}
	}
}

func TestPythonCheckProjectsPinnedDriver(t *testing.T) {
	const driver = "import sys\nprint(sys.argv[1])\n"
	const candidatePath = "/fixture/program/tools/standalone.py"
	const expectedStdout = "host-only expected output\n"
	for _, version := range []int{contracts.Version, contracts.PythonCLICheckOutputLimitVersion} {
		check := &contracts.PythonCLICheck{
			SchemaVersion: version, File: "tools/standalone.py", Driver: driver,
			Cases: []contracts.PythonCLICase{
				{Args: []string{"--input", "name", "7", "last"}, Stdin: "read this\n", ExpectedStdout: expectedStdout, ExpectedExit: 19},
				{ExpectedStdout: expectedStdout},
			},
		}
		recipe, err := renderPythonCheck(check, guestRecipe)
		if err != nil {
			t.Fatal(err)
		}
		pin, err := check.Digest()
		if err != nil || (Runner{PythonCheck: check}).ExpectedCandidateCheckSHA256() != pin {
			t.Fatalf("runner did not pin the configured check: %v", err)
		}
		for _, required := range []string{
			"# approved Python CLI check " + pin + "\n",
			`(( ${#payload} >= 1 && ${#payload} <= 10924 )) || unknown`,
			`$payload != *[!A-Za-z0-9+/=]*`,
			"candidate_check_driver_sha256=" + contracts.SHA256([]byte(driver)) + "\n",
			"candidate_check_driver_b64=" + base64.StdEncoding.EncodeToString([]byte(driver)) + "\n",
			`base64 --decode > "$check_root/fixture/driver.py" || unknown`,
			`sha256sum --check --status || unknown`,
			`chmod 0444 "$check_root/fixture/driver.py" || unknown`,
		} {
			if !strings.Contains(recipe, required) {
				t.Errorf("verifier recipe missing %q", required)
			}
		}
		if strings.Contains(recipe, driver) || strings.Contains(recipe, strings.TrimSpace(expectedStdout)) {
			t.Fatal("driver was interpolated into shell or host-only expected output reached the recipe")
		}
		_, encoded, found := strings.Cut(recipe, "candidate_check_inputs_b64=")
		if !found {
			t.Fatal("missing verifier input projection")
		}
		encoded, _, _ = strings.Cut(encoded, "\n")
		payload, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		var actual struct {
			Program string `json:"program"`
			Cases   []struct {
				Args  []string `json:"args"`
				Stdin string   `json:"stdin"`
			} `json:"cases"`
		}
		if err := json.Unmarshal(payload, &actual); err != nil {
			t.Fatal(err)
		}
		if actual.Program != "/fixture/driver.py" || len(actual.Cases) != 2 ||
			!slices.Equal(actual.Cases[0].Args, []string{candidatePath, "--input", "name", "7", "last"}) ||
			!slices.Equal(actual.Cases[1].Args, []string{candidatePath}) ||
			actual.Cases[0].Stdin != check.Cases[0].Stdin || actual.Cases[1].Stdin != "" ||
			strings.Contains(string(payload), "expected") {
			t.Fatalf("unexpected isolated driver projection: %s", payload)
		}
		request := contracts.LaunchRequest{Kind: contracts.KindFixture, Verification: &contracts.CandidateCheck{
			File: check.File, CheckSHA256: pin,
		}}
		if err := (Runner{PythonCheck: check}).ValidateLaunchTransport(request); err != nil {
			t.Fatalf("matching driver launch rejected: %v", err)
		}
		check.Driver = driver + "# changed driver\n"
		if (Runner{PythonCheck: check}).ValidateLaunchTransport(request) == nil {
			t.Fatal("changing the driver preserved grant identity")
		}
	}
}

func TestPythonCheckWithoutDriverBoundsNewStartsAndRecoversLegacyIdentity(t *testing.T) {
	// Captured from the production renderer before the payload guard changed.
	for _, legacy := range []struct {
		version        int
		checkSHA256    string
		renderedSHA256 string
		runnerID       string
	}{
		{contracts.Version, "4733b6d157531ed8a09ccc50478e43f897ef4d0aed07449c65c370b047487057", "e92483ebd48aaa0202aba408c350c4c36196269d9c143666834674439854e2e7", "lima-707e2bc356079e0ca9f7a01b64b10099"},
		{contracts.PythonCLICheckOutputLimitVersion, "cce67a93ea4b7fedc00639a08d679e5555f6113ebca4aef3581a430d53af2ccb", "7c87c64c6c1976da1bd1616bb332f8bd9930251033834d6f530bbdfec4f7cf5e", "lima-d63dcb55797e2dd6e1c7d1808b0dade7"},
	} {
		check := &contracts.PythonCLICheck{
			SchemaVersion: legacy.version, File: "tools/standalone.py",
			Cases: []contracts.PythonCLICase{{Args: []string{"--convert"}, Stdin: "5\n", ExpectedStdout: "private-reference\n"}},
		}
		pin, err := check.Digest()
		if err != nil || pin != legacy.checkSHA256 {
			t.Fatalf("schema %d no-driver check identity changed: %s (%v)", legacy.version, pin, err)
		}
		shell, err := renderPythonCheck(check, guestRecipe)
		if err != nil || !strings.Contains(shell, boundedPythonPayloadGuard) || strings.Contains(shell, legacyPythonPayloadGuard) {
			t.Fatalf("schema %d no-driver shell lacks the bounded guard: %v", legacy.version, err)
		}
		old := strings.Replace(shell, boundedPythonPayloadGuard, legacyPythonPayloadGuard, 1)
		tx := transport{home: "/test/guest", instance: "guest", binaryDigest: strings.Repeat("a", 64), recipe: shell, pythonCheck: check}
		tx.id = tx.recipeRunnerID(shell)
		if contracts.SHA256([]byte(old)) != legacy.renderedSHA256 || tx.recipeRunnerID(old) != legacy.runnerID {
			t.Fatalf("schema %d pre-change no-driver identity drifted", legacy.version)
		}
		if got := tx.recoverVerifierLaunch("start", legacy.runnerID); got.id != tx.id {
			t.Fatal("new no-driver start selected the old guard")
		}
		for _, op := range []string{"observe", "stop"} {
			if got := tx.recoverVerifierLaunch(op, legacy.runnerID); got.id != legacy.runnerID || got.recipe != old {
				t.Fatalf("%s did not recover the historical no-driver recipe", op)
			}
		}
	}
}

func TestFixedVerifierBoundsNewStartsAndRecoversLegacyIdentity(t *testing.T) {
	inputs, err := json.Marshal(candidateCheckDefinition.Inputs)
	if err != nil {
		t.Fatal(err)
	}
	legacy := "candidate_check_inputs_b64=" + base64.StdEncoding.EncodeToString(inputs) + "\n" +
		"candidate_check_recipe=$(cat <<'FACTORY_CHECK_PY'\n" + candidateCheckSource + "FACTORY_CHECK_PY\n)\n" + guestRecipe
	if strings.Count(legacy, legacyPythonPayloadGuard) != 1 {
		t.Fatal("fixed verifier historical guard changed")
	}
	bounded := strings.Replace(legacy, legacyPythonPayloadGuard, boundedPythonPayloadGuard, 1)
	tx := transport{home: "/test/guest", instance: "guest", binaryDigest: strings.Repeat("a", 64), recipe: bounded}
	tx.id = tx.recipeRunnerID(bounded)
	legacyID := tx.recipeRunnerID(legacy)
	// Captured from the protected base's fixed verifier recipe.
	if contracts.SHA256([]byte(legacy)) != "05e14619a6bc33250a6870e6c758230713273361d7e2ca1b2bae6a85f6b154ce" ||
		legacyID != "lima-e3de2f5e4df2ff89389b745b6a4d07aa" {
		t.Fatal("pre-change fixed verifier identity or recipe drifted")
	}
	if tx.id == legacyID || strings.Contains(bounded, legacyPythonPayloadGuard) {
		t.Fatal("fixed verifier still starts with the historical guard")
	}
	if got := tx.recoverVerifierLaunch("start", legacyID); got.id != tx.id {
		t.Fatal("new fixed verifier start selected the historical recipe")
	}
	for _, op := range []string{"observe", "stop"} {
		if got := tx.recoverVerifierLaunch(op, legacyID); got.id != legacyID || got.recipe != legacy {
			t.Fatalf("%s did not recover the historical fixed verifier recipe", op)
		}
		if got := tx.recoverVerifierLaunch(op, "unrelated"); got.id != tx.id {
			t.Fatalf("%s accepted an unrelated runner", op)
		}
	}
	if got := (transport{recipe: "native recipe", id: "native"}).recoverVerifierLaunch("observe", legacyID); got.id != "native" {
		t.Fatal("native runner accepted a verifier identity")
	}
}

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

func TestPythonCheckV2ReadbackOfOutputLimit(t *testing.T) {
	check := &contracts.PythonCLICheck{
		SchemaVersion: contracts.PythonCLICheckOutputLimitVersion, File: "command.py",
		Cases: []contracts.PythonCLICase{{ExpectedStdout: "answer\n"}},
	}
	pin, err := check.Digest()
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := renderPythonCheck(check, guestRecipe)
	if err != nil || !strings.Contains(recipe, pythonCheckV2Source) || strings.Contains(recipe, pythonCheckSource) {
		t.Fatalf("version 2 did not select the overflow-reporting verifier: %v", err)
	}
	legacy := *check
	legacy.SchemaVersion = contracts.Version
	oldPin, err := legacy.Digest()
	if err != nil || oldPin == pin || contracts.SHA256([]byte(pythonCheckRecipe(&legacy))) !=
		"a05197c170e134ce8fa5010f1ba7962ac96f5cf7a484c9181678133d197d0b2c" {
		t.Fatalf("previous check version did not retain its distinct definition and script pin: %v", err)
	}
	unknown := *check
	unknown.SchemaVersion++
	if _, err := unknown.Digest(); err == nil {
		t.Fatal("unrecognized verifier version accepted")
	}

	req := launchFixture(t).Request
	req.Ref.StepID, req.FixtureSeconds, req.OutputLimit = "verifier", 0, contracts.MaxPythonObservation
	req.PolicySHA256 = strings.Repeat("a", 64)
	builder := req.Ref
	builder.StepID = "builder"
	req.Verification = &contracts.CandidateCheck{
		Builder: builder, EnrollmentSHA256: req.PolicySHA256, BaseRevision: "base",
		CandidateRevision: "candidate", TreeObjectID: "tree", SourceSHA256: req.PolicySHA256,
		CheckSHA256: pin, File: check.File,
	}
	in, err := req.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	binding, err := contracts.Digest(*req.Verification)
	if err != nil {
		t.Fatal(err)
	}
	frame := func(body string) map[string]string {
		values := exitResponse(in)
		values["exit_code"] = "0"
		values["truncated"] = "false"
		values["candidate_check_binding"] = binding
		values["candidate_cli_output_0"] = base64.StdEncoding.EncodeToString([]byte(body))
		values["stdout_bytes"] = strconv.Itoa(len(body))
		values["stdout_sha256"] = contracts.SHA256([]byte(body))
		return values
	}
	const overflow = `{"failure":"stdout_limit","observed_bytes":257}` + "\n"
	values := frame(overflow)
	got, err := observationForCheck(in, values, time.Now().UTC(), check)
	if err != nil || got.Verification == nil || got.Verification.Verdict != "failed" ||
		got.Verification.FailureReason != contracts.PythonStdoutLimit {
		t.Fatalf("did not get a verified candidate rejection: %+v %v", got, err)
	}
	if _, _, err := classifyPythonCheck([]byte(overflow), &legacy); err == nil {
		t.Fatal("the older check accepted version 2 evidence")
	}
	got, err = observationForCheck(in, frame(`[{"exit":0,"stdout":"YW5zd2VyCg=="}]`), time.Now().UTC(), check)
	if err != nil || got.Verification == nil || got.Verification.Verdict != "passed" || got.Verification.FailureReason != "" {
		t.Fatalf("could not read an ordinary passing check: %+v %v", got, err)
	}
	asCandidateStdout := base64.StdEncoding.EncodeToString([]byte(overflow))
	got, err = observationForCheck(in, frame(`[{"exit":0,"stdout":"`+asCandidateStdout+`"}]`), time.Now().UTC(), check)
	if err != nil || got.Verification == nil || got.Verification.Verdict != "failed" || got.Verification.FailureReason != "" {
		t.Fatalf("candidate stdout was mistaken for verifier metadata: %+v %v", got, err)
	}
	for _, contents := range []string{
		`{"failure":"stdout_limit","observed_bytes":256}`,
		`{"failure":"stdout_limit","observed_bytes":257,"observed_bytes":257}`,
		`{"failure":"stdout_limit","observed_bytes":257,"stdout":"fixture"}`,
		`{"failure":"stdout_limit"}`,
		`{"failure":"signal","observed_bytes":257}`,
		`[{"exit":-9,"stdout":""}]`,
		`[]`,
	} {
		if _, err := observationForCheck(in, frame(contents), time.Now().UTC(), check); err == nil {
			t.Errorf("accepted inconsistent verifier frame %s", contents)
		}
	}
	for _, change := range []struct{ field, value string }{
		{"output", "unknown"}, {"truncated", "true"}, {"stdout_bytes", "1"},
		{"stdout_sha256", req.PolicySHA256}, {"exit_code", "2"}, {"cgroup_absent", "false"},
		{"candidate_check_binding", req.PolicySHA256}, {"candidate_cli_output_0", ""},
	} {
		t.Run(change.field, func(t *testing.T) {
			bad := maps.Clone(values)
			bad[change.field] = change.value
			if _, err := observationForCheck(in, bad, time.Now().UTC(), check); err == nil {
				t.Fatal("accepted a mismatched capture as an observed failure")
			}
		})
	}
}
