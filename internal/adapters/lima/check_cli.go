package lima

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

//go:embed check_cli.py
var pythonCheckSource string

//go:embed check_cli_v2.py
var pythonCheckV2Source string

const legacyPythonPayloadGuard = `    [[ ${candidate_check_payload:-} =~ ^[A-Za-z0-9+/=]{1,10924}$ && -x /usr/bin/python3.12 ]] || unknown`

const boundedPythonPayloadGuard = `    payload=${candidate_check_payload:-}
    (( ${#payload} >= 1 && ${#payload} <= 10924 )) || unknown
    [[ $payload != *[!A-Za-z0-9+/=]* && -x /usr/bin/python3.12 ]] || unknown`

func pythonCheckRecipe(check *contracts.PythonCLICheck) string {
	if check.SchemaVersion == contracts.PythonCLICheckOutputLimitVersion {
		return pythonCheckV2Source
	}
	return pythonCheckSource
}

func (r Runner) ExpectedCandidateCheckSHA256() string {
	if r.PythonCheck == nil {
		return CandidateCheckSHA256()
	}
	digest, _ := r.PythonCheck.Digest()
	return digest
}

func renderPythonCheck(check *contracts.PythonCLICheck, recipe string) (string, error) {
	digest, err := check.Digest()
	if err != nil {
		return "", err
	}
	type input struct {
		Args  []string `json:"args"`
		Stdin string   `json:"stdin"`
	}
	candidatePath := "/fixture/program/" + check.File
	program := candidatePath
	if check.Driver != "" {
		program = "/fixture/driver.py"
	}
	inputs := make([]input, len(check.Cases))
	for i, vector := range check.Cases {
		args := vector.Args
		if check.Driver != "" {
			args = append([]string{candidatePath}, args...)
		}
		inputs[i] = input{Args: args, Stdin: vector.Stdin}
	}
	payload, err := json.Marshal(struct {
		Program string  `json:"program"`
		Cases   []input `json:"cases"`
	}{Program: program, Cases: inputs})
	if err != nil {
		return "", err
	}
	// Render only the opt-in recipe. Existing launch and recovery identities
	// include the legacy shell and must retain their original bytes.
	const bound = `$(stat -c %s "$record/stdout") -le 128`
	const staged = `"$check_root/fixture/percent.py"`
	const stage = `    printf '%s' "$candidate_check_payload" | base64 --decode > ` + staged
	const legacyFrame = `    printf 'candidate_check_binding=%s\ncandidate_check_output=%s\n' \
      "$check_binding" "$(base64 --wrap=0 -- "$record/stdout")"`
	const cliFrame = `    local framed part
    framed=$(base64 --wrap=0 -- "$record/stdout") || unknown
    printf 'candidate_check_binding=%s\n' "$check_binding"
    for ((part=0; part*200<${#framed}; part++)); do
      printf 'candidate_cli_output_%s=%s\n' "$part" "${framed:part*200:200}"
    done`
	const isolate = `-p 'MemoryMax=96M')`
	if strings.Count(recipe, bound) != 1 || strings.Count(recipe, staged) != 3 ||
		strings.Count(recipe, stage) != 1 || strings.Count(recipe, isolate) != 1 || strings.Count(recipe, legacyFrame) != 1 {
		return "", contracts.Reject(contracts.CodeInvalid, "Python CLI check requires a known guest observation boundary")
	}
	stageInput := "    install -d -m 0755 \"$(dirname -- \"$check_root/fixture/program/$candidate_check_file\")\" || unknown\n" +
		strings.Replace(stage, staged, `"$check_root/fixture/program/$candidate_check_file"`, 1)
	// Every Python CLI check stages a candidate source before its isolated
	// verifier unit starts. Bound the guard for both driver and no-driver checks.
	if strings.Count(recipe, legacyPythonPayloadGuard) != 1 {
		return "", contracts.Reject(contracts.CodeInvalid, "Python check requires a known guest payload guard")
	}
	recipe = strings.Replace(recipe, legacyPythonPayloadGuard, boundedPythonPayloadGuard, 1)
	driverInput := ""
	if check.Driver != "" {
		const driverStage = `    [[ ${candidate_check_driver_b64:-} =~ ^[A-Za-z0-9+/=]{1,MAX_DRIVER_BASE64}$ &&
       ${candidate_check_driver_sha256:-} =~ ^[a-f0-9]{64}$ ]] || unknown
    printf '%s' "$candidate_check_driver_b64" | base64 --decode > "$check_root/fixture/driver.py" || unknown
    [[ $(stat -c %s "$check_root/fixture/driver.py") -le MAX_DRIVER_BYTES ]] || unknown
    printf '%s  %s\n' "$candidate_check_driver_sha256" "$check_root/fixture/driver.py" |
      sha256sum --check --status || unknown
    chmod 0444 "$check_root/fixture/driver.py" || unknown
`
		limits := strings.NewReplacer(
			"MAX_DRIVER_BASE64", strconv.Itoa(base64.StdEncoding.EncodedLen(contracts.MaxPythonCheckDriver)),
			"MAX_DRIVER_BYTES", strconv.Itoa(contracts.MaxPythonCheckDriver),
		)
		stageInput = limits.Replace(driverStage) + stageInput
		driverInput = "candidate_check_driver_b64=" + base64.StdEncoding.EncodeToString([]byte(check.Driver)) + "\n" +
			"candidate_check_driver_sha256=" + contracts.SHA256([]byte(check.Driver)) + "\n"
	}
	recipe = strings.NewReplacer(
		bound, `$(stat -c %s "$record/stdout") -le `+strconv.Itoa(contracts.MaxPythonObservation),
		stage, stageInput,
		staged, `"$check_root/fixture/program/$candidate_check_file"`,
		legacyFrame, cliFrame,
		isolate, `-p 'MemoryMax=96M' -p 'SystemCallFilter=~@debug pidfd_getfd')`,
	).Replace(recipe)
	// File has already passed the literal relative path syntax check.
	return "# approved Python CLI check " + digest + "\n" +
		"candidate_check_file=" + check.File + "\n" +
		"candidate_check_inputs_b64=" + base64.StdEncoding.EncodeToString(payload) + "\n" +
		driverInput +
		"candidate_check_recipe=$(cat <<'FACTORY_CHECK_PY'\n" + pythonCheckRecipe(check) + "FACTORY_CHECK_PY\n)\n" + recipe, nil
}

func classifyPythonCheck(data []byte, check *contracts.PythonCLICheck) (passed bool, failureReason string, err error) {
	if check.SchemaVersion == contracts.PythonCLICheckOutputLimitVersion &&
		bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		var overflow struct {
			Failure       string `json:"failure"`
			ObservedBytes int    `json:"observed_bytes"`
		}
		if jsoninput.Decode(data, &overflow) != nil || overflow.Failure != contracts.PythonStdoutLimit ||
			overflow.ObservedBytes != contracts.MaxPythonCaseStdout+1 {
			return false, "", contracts.Reject(contracts.CodeUnknown, "Python CLI output limit observation is malformed")
		}
		return false, contracts.PythonStdoutLimit, nil
	}
	passed, err = matchesPythonCheck(data, check)
	return passed, "", err
}

func matchesPythonCheck(data []byte, check *contracts.PythonCLICheck) (bool, error) {
	var results []struct {
		Exit   *int    `json:"exit"`
		Stdout *string `json:"stdout"`
	}
	if jsoninput.Decode(data, &results) != nil || len(results) != len(check.Cases) {
		return false, contracts.Reject(contracts.CodeUnknown, "Python CLI observations failed frame validation")
	}
	passed := true
	for i, got := range results {
		if got.Exit == nil || *got.Exit < 0 || *got.Exit > 255 || got.Stdout == nil {
			return false, contracts.Reject(contracts.CodeUnknown, "Python CLI observations failed case validation")
		}
		raw, err := base64.StdEncoding.Strict().DecodeString(*got.Stdout)
		if err != nil || len(raw) > contracts.MaxPythonCaseStdout {
			return false, contracts.Reject(contracts.CodeUnknown, "Python CLI observations exceeded their output limit")
		}
		want := check.Cases[i]
		passed = passed && *got.Exit == want.ExpectedExit && bytes.Equal(raw, []byte(want.ExpectedStdout))
	}
	return passed, nil
}
