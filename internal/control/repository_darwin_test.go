package control

import (
	"os"
	"syscall"
	"testing"
)

func TestAPFSIdentity(t *testing.T) {
	p := t.TempDir() + "/git"
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		s, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		id, err := stableDirectory(f, s.Sys().(*syscall.Stat_t))
		if err != nil || id == "" {
			t.Fatalf("missing APFS identity: %v", err)
		}
		return id
	}
	first := read()
	if first != read() {
		t.Fatal("reopen changed identity")
	}
	if err := os.Rename(p, p+"-retired"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	if first == read() {
		t.Fatal("accepted replacement")
	}
}
