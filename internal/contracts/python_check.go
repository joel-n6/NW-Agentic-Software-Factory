package contracts

import (
	"strings"
	"unicode/utf8"
)

const (
	MaxPythonCheckCases  = 8
	MaxPythonCaseStdout  = 256
	MaxPythonObservation = 4096
	MaxPythonCheckDriver = 4096

	// PythonCLICheckOutputLimitVersion can prove a candidate exceeded the
	// stdout bound. Version 1 keeps its original inconclusive behavior.
	PythonCLICheckOutputLimitVersion = 2
)

// PythonCLICheck is private operator configuration for one independently
// selected tracked file. An optional driver receives the candidate path as
// its first argument. Expected values stay with the verifier host.
type PythonCLICheck struct {
	SchemaVersion int             `json:"schema_version"`
	File          string          `json:"file"`
	Cases         []PythonCLICase `json:"cases"`
	Driver        string          `json:"driver,omitempty"`
}

type PythonCLICase struct {
	Args           []string `json:"args"`
	Stdin          string   `json:"stdin"`
	ExpectedStdout string   `json:"expected_stdout"`
	ExpectedExit   int      `json:"expected_exit"`
}

func PythonCheckPath(name string) bool {
	return ValidProposalPath(name) && strings.HasSuffix(name, ".py")
}

func (c PythonCLICheck) Digest() (string, error) {
	if (c.SchemaVersion != Version && c.SchemaVersion != PythonCLICheckOutputLimitVersion) ||
		!PythonCheckPath(c.File) || len(c.Cases) == 0 || len(c.Cases) > MaxPythonCheckCases {
		return "", Reject(CodeInvalid, "Python CLI check requires a tracked .py path and bounded cases")
	}
	if c.Driver != "" && (len(c.Driver) > MaxPythonCheckDriver || !ValidCandidateCheckSource(c.Driver)) {
		return "", Reject(CodeInvalid, "Python check driver requires at most 4096 bytes of UTF-8 source without NUL")
	}
	for _, check := range c.Cases {
		if len(check.Args) > 4 || len(check.Stdin) > 256 || len(check.ExpectedStdout) > MaxPythonCaseStdout ||
			check.ExpectedExit < 0 || check.ExpectedExit > 255 || !utf8.ValidString(check.Stdin) || !utf8.ValidString(check.ExpectedStdout) || strings.ContainsRune(check.Stdin, 0) ||
			strings.ContainsRune(check.ExpectedStdout, 0) {
			return "", Reject(CodeInvalid, "Python CLI check case exceeds its arguments, input, output, or exit bounds")
		}
		for _, arg := range check.Args {
			if len(arg) > 128 || !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
				return "", Reject(CodeInvalid, "Python CLI check argument exceeds its limits")
			}
		}
	}
	return Digest(c)
}
