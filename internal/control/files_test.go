package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func TestInputRejectsAmbiguity(t *testing.T) {
	for name, input := range map[string]string{
		"duplicate":        `{"schema_version":1,"schema_version":2}`,
		"nested duplicate": `{"scope":{"project_id":"a","project_id":"b"}}`,
		"case alias":       `{"scope":{"project_id":"a","PROJECT_ID":"b"}}`,
		"unicode alias":    `{"scope":{},"ſcope":{}}`,
		"invalid utf8":     "{\"message\":\"\xff\"}",
		"unknown":          `{"not_in_contract":true}`,
		"trailing":         `{} {}`,
		"oversized":        strings.Repeat(" ", jsoninput.MaxBytes+1),
		"malformed":        `{"schema_version":`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "input.json")
			if err := os.WriteFile(path, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadManifest(path); err == nil {
				t.Fatal("accepted ambiguous or incompatible input")
			}
		})
	}
}

func TestReceiptRefusesSymlinkAndPublicMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "receipt")
	if err := os.WriteFile(path, []byte(`{}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadReceipt(path); err == nil {
		t.Fatal("accepted shared receipt")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadReceipt(link); err == nil {
		t.Fatal("accepted receipt symlink")
	}
}

func FuzzJSONKeys(f *testing.F) {
	f.Add(`{"scope":{"project_id":"a"}}`)
	f.Add(`{"a":1,"a":2}`)
	f.Add(`[[[]]]`)
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > jsoninput.MaxBytes {
			t.Skip()
		}
		path := filepath.Join(t.TempDir(), "input")
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		_, _ = LoadManifest(path)
	})
}
