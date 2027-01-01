package contracts

// RepairTrialFile is the isolated percentage fixture. A signed grant for a
// different Python file does not enroll it in the percentage observer.
const RepairTrialFile = "docs/trials/percent.py"
const RepairTrialBase = "def clamp_percent(value):\n    return value\n"

// RepairTrialInputs returns independent task and verification inputs. The
// function-only module needs a driver in the isolated verifier. Neither the
// driver nor its answers are part of the public issue or candidate prompt.
func RepairTrialInputs() (PublicFileTask, PythonCLICheck, error) {
	check := PythonCLICheck{SchemaVersion: PythonCLICheckOutputLimitVersion, File: RepairTrialFile,
		Driver: "import runpy, sys\nclamp = runpy.run_path(sys.argv[1])['clamp_percent']\nprint(clamp(int(input())))\n"}
	for _, pair := range [][2]string{{"-1000", "0"}, {"-1", "0"}, {"0", "0"}, {"1", "1"}, {"99", "99"}, {"100", "100"}, {"101", "100"}, {"1000", "100"}} {
		check.Cases = append(check.Cases, PythonCLICase{Stdin: pair[0] + "\n", ExpectedStdout: pair[1] + "\n"})
	}
	pin, err := check.Digest()
	if err != nil {
		return PublicFileTask{}, PythonCLICheck{}, err
	}
	task := PublicFileTask{SchemaVersion: Version, File: RepairTrialFile, PreimageSHA256: SHA256([]byte(RepairTrialBase)), CheckSHA256: pin,
		Instructions: "Clamp integer percentages to the inclusive range 0 to 100.\n" +
			"Preserve every in-range integer.\n" +
			"Keep the existing function signature, use one nested min and max return expression, and add no other code."}
	return task, check, task.Validate()
}

const (
	HandoffOriginalOnly         = "original_only"
	HandoffOriginalAndCorrected = "original_and_corrected"
)

// LocalHandoffOptIn is a limit on the service role in ADR-0038. The zero
// value keeps the owner path and must stay absent from historical encodings.
type LocalHandoffOptIn struct {
	Version int    `json:"version"`
	Mode    string `json:"mode"`
}

func (o LocalHandoffOptIn) valid() bool {
	return o == (LocalHandoffOptIn{}) ||
		o.Version == 1 && (o.Mode == HandoffOriginalOnly || o.Mode == HandoffOriginalAndCorrected)
}

// ValidFor checks the configuration shape. A disabled option is valid for
// existing tasks but cannot authorize any handoff.
func (o LocalHandoffOptIn) ValidFor(file, taskSHA256 string) bool {
	if o == (LocalHandoffOptIn{}) {
		return true
	}
	if !o.valid() || file != RepairTrialFile {
		return false
	}
	task, _, err := RepairTrialInputs()
	if err != nil {
		return false
	}
	digest, err := Digest(task)
	return err == nil && digest == taskSHA256
}
