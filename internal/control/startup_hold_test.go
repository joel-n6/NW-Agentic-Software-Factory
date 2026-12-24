package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func startupFixture(t *testing.T) (string, trialController) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir, trialController{Scope: contracts.Scope{ProjectID: "demo", RepositoryID: "example", SourceID: "native"}, Revision: contracts.SHA256([]byte("pinned"))}
}

func TestStartupHoldIsOnePerAdmission(t *testing.T) {
	dir, c := startupFixture(t)
	var out bytes.Buffer
	if err := runEnrolledTrial(t.Context(), &out, true, dir, c); !errors.Is(err, providerconfig.ErrConflict) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 || out.Len() != 0 {
		t.Fatal("check-only invocation changed the store")
	}
	for i := 0; i < 3; i++ {
		if err := runEnrolledTrial(t.Context(), &out, false, dir, c); !errors.Is(err, providerconfig.ErrConflict) {
			t.Fatal(err)
		}
	}
	var row startupHold
	if err := json.Unmarshal(out.Bytes(), &row); err != nil || row.Scope != c.Scope || row.Revision != c.Revision || row.Reason != "authority_unconfirmed" || row.Action == "" {
		t.Fatal(row, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	path := filepath.Join(dir, files[0].Name())
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, out.Bytes()) {
		t.Fatal("hold differs from event")
	}
	info, err := os.Lstat(path)
	if err != nil || !ownedMode(info, 0600) {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err = runEnrolledTrial(t.Context(), &out, false, dir, c); !errors.Is(err, providerconfig.ErrInvalid) || out.Len() != 0 {
		t.Fatal("damaged evidence replaced or ignored", err)
	}
	c.Revision = contracts.SHA256([]byte("different"))
	if err = runEnrolledTrial(t.Context(), &out, false, dir, c); !errors.Is(err, providerconfig.ErrConflict) || out.Len() == 0 {
		t.Fatal("different revision suppressed", err)
	}
}

func TestStartupHoldConcurrentServiceFailures(t *testing.T) {
	dir, c := startupFixture(t)
	var outputs [12]bytes.Buffer
	var group sync.WaitGroup
	for i := range outputs {
		group.Go(func() {
			if err := recordStartupHold(dir, c, &outputs[i], errors.New("private service detail")); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	var all bytes.Buffer
	for i := range outputs {
		all.Write(outputs[i].Bytes())
	}
	var row startupHold
	if err := json.Unmarshal(all.Bytes(), &row); err != nil || row.Reason != "preflight_unavailable" || bytes.Contains(all.Bytes(), []byte("private service detail")) {
		t.Fatal(row, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}
