package worker

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBrokerJournalDecodesTheInspectedDescriptor(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("read-only access requires an unprivileged fixture")
	}
	for _, name := range []string{intentFile, receiptFile} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			namePath := filepath.Join(dir, name)
			if err := os.WriteFile(namePath, []byte(`{"value":"pinned"}`), 0o400); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(namePath)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			inspect := func(checked *os.File) bool { return checked == file }
			entry, err := pinBrokerJournalEntry(file, unix.AT_FDCWD, namePath, false, uint32(os.Geteuid()), 128, inspect)
			if err != nil {
				t.Fatal(err)
			}
			pinned := brokerJournal{entries: []brokerJournalEntry{entry}, intent: file, receipt: file}
			if err := pinned.verify(inspect); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(namePath, namePath+".original"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(namePath, []byte(`{"value":"unverified"}`), 0o400); err != nil {
				t.Fatal(err)
			}
			var observed map[string]string
			if err := pinned.read(name, &observed); err != nil || observed["value"] != "pinned" {
				t.Fatalf("journal decode reopened the record path: %v", err)
			}
			if err := pinned.verify(inspect); !errors.Is(err, errBrokerJournal) {
				t.Fatal("stale descriptor passed the pre-dispatch verification")
			}
		})
	}
}

func TestBrokerJournalRejectsHardLinksOversizeAndChangedMetadata(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("read-only access requires an unprivileged fixture")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, receiptFile)
	if err := os.WriteFile(path, []byte(`{"value":"original"}`), 0o400); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	uid := uint32(os.Geteuid())
	inspect := func(checked *os.File) bool { return checked == file }

	if _, err := pinBrokerJournalEntry(file, unix.AT_FDCWD, path, false, uid, 8, inspect); !errors.Is(err, errBrokerJournal) {
		t.Fatal("oversize record passed admission")
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := pinBrokerJournalEntry(file, unix.AT_FDCWD, path, false, uid, 128, inspect); !errors.Is(err, errBrokerJournal) {
		t.Fatal("hard-linked record passed admission")
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	entry, err := pinBrokerJournalEntry(file, unix.AT_FDCWD, path, false, uid, 128, inspect)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"value":"modified"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	if entry.readOnly(inspect) {
		t.Fatal("same-inode, same-size changed record passed verification")
	}
}
