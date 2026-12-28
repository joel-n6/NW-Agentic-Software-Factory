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

func TestStartupNotificationAcrossRestart(t *testing.T) {
	dir, c := startupFixture(t)
	// The process can die between durable recording and delivery.
	if err := recordStartupHold(dir, c, brokenStartupWriter{}, providerconfig.ErrDenied); err == nil {
		t.Fatal("missing delivery failure")
	}
	root, err := privateInstallRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	first, err := readStartupNotice(root, c)
	if err != nil || first.Acknowledged || !contracts.IsDigest(first.ID) || first.Hold.Reason != "authority_unconfirmed" {
		t.Fatal(first, err)
	}
	for _, change := range []string{"revision", "repository"} {
		other := c
		if change == "revision" {
			other.Revision = contracts.SHA256([]byte("other"))
		} else {
			other.Scope.RepositoryID = "another"
		}
		if err := recordStartupHold(dir, other, &bytes.Buffer{}, nil); err != nil {
			t.Fatal(err)
		}
		if err := acknowledgeStartupNotice(root, other, first.ID); !errors.Is(err, providerconfig.ErrConflict) {
			t.Fatal(change, err)
		}
		if n, err := readStartupNotice(root, other); err != nil || n.Acknowledged {
			t.Fatal(change, n, err)
		}
	}
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			if err := acknowledgeStartupNotice(root, c, first.ID); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	reopened, err := privateInstallRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	first.Acknowledged = true
	if got, err := readStartupNotice(reopened, c); err != nil || got != first {
		t.Fatal(got, err)
	}
	var out bytes.Buffer
	if err := runEnrolledTrial(t.Context(), &out, false, dir, c); !errors.Is(err, providerconfig.ErrConflict) || out.Len() != 0 {
		t.Fatal("ack changed admission or repeated delivery", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 4 {
		t.Fatal(files, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seen-startup-"+first.ID+".json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := acknowledgeStartupNotice(root, c, first.ID); !errors.Is(err, providerconfig.ErrInvalid) {
		t.Fatal("accepted damaged notification", err)
	}
}

type brokenStartupWriter struct{}

func (brokenStartupWriter) Write([]byte) (int, error) { return 0, errors.New("delivery interrupted") }

func TestStartupNotificationRejectsUntrustedText(t *testing.T) {
	dir, c := startupFixture(t)
	if err := recordStartupHold(dir, c, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	root, err := privateInstallRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	notice, err := readStartupNotice(root, c)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := contracts.Digest(c.Scope)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "startup-"+scope+"-"+c.Revision+".json")
	for _, field := range []string{"reason", "action", "mismatch"} {
		h := notice.Hold
		switch field {
		case "reason":
			h.Reason = "private data"
		case "action":
			h.Action = "leaked credentials"
		case "mismatch":
			h.Reason = "authority_unconfirmed"
		}
		raw, err := json.Marshal(h)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(raw, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := readStartupNotice(root, c); !errors.Is(err, providerconfig.ErrInvalid) || got != (startupNotice{}) {
			t.Fatal(field, "invalid notice disclosed")
		}
		var out bytes.Buffer
		if err := recordStartupHold(dir, c, &out, nil); !errors.Is(err, providerconfig.ErrInvalid) || out.Len() != 0 {
			t.Fatal(field, "accepted damaged notice", err)
		}
	}
}
