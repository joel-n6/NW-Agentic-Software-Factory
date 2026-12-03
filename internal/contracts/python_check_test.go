package contracts

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPythonCheckDriverValidationAndDigest(t *testing.T) {
	for _, version := range []int{Version, PythonCLICheckOutputLimitVersion} {
		check := PythonCLICheck{
			SchemaVersion: version, File: "tool.py",
			Cases: []PythonCLICase{{ExpectedStdout: "answer\n"}},
		}
		legacyPin, err := check.Digest()
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(check)
		if err != nil || strings.Contains(string(data), `"driver"`) {
			t.Fatalf("empty driver changed legacy JSON: %s (%v)", data, err)
		}
		check.Driver = "#" + strings.Repeat("é", (MaxPythonCheckDriver-2)/2) + "\n"
		if len(check.Driver) != MaxPythonCheckDriver {
			t.Fatal("test driver does not reach the byte bound")
		}
		driverPin, err := check.Digest()
		if err != nil || driverPin == legacyPin {
			t.Fatalf("driver at the byte bound was rejected or did not change the digest: %v", err)
		}
		check.Driver = "print('different driver')\n"
		if changedPin, err := check.Digest(); err != nil || changedPin == driverPin {
			t.Fatalf("different driver did not change the digest: %v", err)
		}
		for _, invalid := range []string{
			strings.Repeat("x", MaxPythonCheckDriver+1),
			strings.Repeat("é", MaxPythonCheckDriver/2+1),
			"# driver contains \x00\n",
			"# invalid UTF-8: \xff\n",
		} {
			check.Driver = invalid
			if _, err := check.Digest(); err == nil {
				t.Fatalf("accepted invalid driver of length %d", len(invalid))
			}
		}
	}
}
