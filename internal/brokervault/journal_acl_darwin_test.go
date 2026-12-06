//go:build darwin && cgo

package brokervault

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"testing"
)

func TestBrokerJournalACLAllowsOnlyBrokerReadGrants(t *testing.T) {
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	probe := func(path string, want bool) {
		t.Helper()
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if CheckWorkerJournalACL(f) != want {
			t.Fatalf("unexpected authorization for fixture %s", filepath.Base(path))
		}
	}
	chmod := func(path, ace string) {
		t.Helper()
		if output, err := exec.CommandContext(t.Context(), "/bin/chmod", "+a", ace, path).CombinedOutput(); err != nil {
			t.Fatalf("set disposable ACL: %v: %s", err, output)
		}
	}
	chmod(root, "user:"+current.Username+" allow list,search,readattr,readsecurity,directory_inherit")
	chmod(root, "user:"+current.Username+" allow read,readattr,readsecurity,file_inherit,directory_inherit,only_inherit")
	probe(root, true)
	step := filepath.Join(root, "step")
	if err := os.Mkdir(step, 0700); err != nil {
		t.Fatal(err)
	}
	probe(step, true)
	for name, ace := range map[string]string{
		"lock":    "user:" + current.Username + " allow writesecurity",
		"intent":  "user:" + current.Username + " allow write",
		"receipt": "everyone allow delete",
	} {
		path := filepath.Join(step, name)
		if err := os.WriteFile(path, []byte("disposable"), 0600); err != nil {
			t.Fatal(err)
		}
		probe(path, true)
		chmod(path, ace)
		probe(path, false)
	}
	chmod(step, "user:"+current.Username+" allow add_file,directory_inherit,only_inherit")
	probe(step, false)
	chmod(root, "everyone allow list")
	probe(root, false)
}
