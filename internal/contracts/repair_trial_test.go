package contracts

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRepairTrialInputs(t *testing.T) {
	task, check, err := RepairTrialInputs()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := check.Digest()
	if err != nil || pin != task.CheckSHA256 || task.PreimageSHA256 != SHA256([]byte(RepairTrialBase)) || task.File != RepairTrialFile || check.File != task.File || len(check.Cases) != 8 || check.Driver == "" {
		t.Fatalf("unexpected task or check: %v", err)
	}
	raw, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"driver", "args", "expected_stdout", "stdin", "runpy"} {
		if strings.Contains(string(raw), private) {
			t.Fatal("check leaked " + private)
		}
	}
	for _, name := range []string{"driver", "answer"} {
		_, changed, err := RepairTrialInputs()
		if err != nil {
			t.Fatal(err)
		}
		if name == "driver" {
			changed.Driver += "\n"
		} else {
			changed.Cases[0].ExpectedStdout = "1\n"
		}
		if got, err := changed.Digest(); err != nil || got == pin {
			t.Fatalf("unbound %s: %v", name, err)
		}
	}
}
