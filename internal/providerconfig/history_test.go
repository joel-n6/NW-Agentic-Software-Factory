package providerconfig

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestHistoryFollowsPublishedRevisionsOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Empty()
	cfg.Involvement = Involvement{"review": "ask"}
	cfg.Connections = []Connection{{ID: "private-name", RouteID: SyntheticRoute, Enabled: true}}
	scope := contracts.Scope{ProjectID: "demo", RepositoryID: "one", SourceID: "native"}
	cfg.Repositories = []Repository{{Scope: scope, Allowed: []string{"private-name"}, Involvement: Involvement{"merge": "block"}}}
	first, err := Save(t.Context(), dir, "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Involvement = Involvement{"review": "block"}
	cfg.Repositories = []Repository{}
	second, err := Save(t.Context(), dir, first.Revision, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Save(t.Context(), dir, first.Revision, cfg); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted stale save")
	}
	root, err := openRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// Simulate interruption between the two syncs.
	if _, err = recordSettings(t.Context(), root, second, Empty(), nil, contracts.SHA256([]byte("unpublished"))); err != nil {
		t.Fatal(err)
	}
	h, err := History(dir)
	if err != nil || h.Current != second.Revision || len(h.Entries) != 2 || h.Entries[0].Previous != first.Revision || h.Entries[1].Previous != "" || h.Unavailable != "" {
		t.Fatal(h, err)
	}
	entry := h.Entries[0]
	if entry.Before["review"] != "ask" || entry.Installation["review"] != "block" || len(entry.Repositories) != 1 || entry.Repositories[0].Scope != scope || !entry.Repositories[0].Removed || entry.Repositories[0].Before["merge"] != "block" {
		t.Fatal(entry)
	}
	path := filepath.Join(dir, historyName(first.Revision))
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("private-name")) || bytes.Contains(raw, []byte(SyntheticRoute)) {
		t.Fatal("connection data persisted")
	}
	if err = os.WriteFile(path, append(raw, ' '), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = History(dir); !errors.Is(err, ErrInvalid) {
		t.Fatal("changed history accepted")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	h, err = History(dir)
	if err != nil || h.Unavailable != first.Revision || len(h.Entries) != 1 {
		t.Fatal("gap not reported", err)
	}
	if err = os.Symlink(settingsFile, path); err != nil {
		t.Fatal(err)
	}
	if _, err = History(dir); err == nil {
		t.Fatal("followed history link")
	}
}
func TestHistoryBoundAndRevisions(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var rev, first string
	for i := 0; i < 11; i++ {
		next, err := Save(t.Context(), dir, rev, Empty())
		if err != nil || rev == next.Revision {
			t.Fatal(err)
		}
		rev = next.Revision
		if i == 0 {
			first = rev
		}
	}
	h, err := History(dir)
	if err != nil || len(h.Entries) != 10 || h.Older != first || h.Current != rev {
		t.Fatal(h, err)
	}
}
