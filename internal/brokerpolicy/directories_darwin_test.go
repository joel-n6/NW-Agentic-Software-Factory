//go:build darwin && cgo

package brokerpolicy

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

// Exercise the real ledger transaction without starting a provider or a worker.
func reserveSynthetic(t *testing.T, p *Policy, uid uint32) {
	t.Helper()
	approved, _, body, _ := prepareGrant(t, 1, "migration", nil)
	approved.WorkerUID = uid
	if err := p.ApprovePlan(t.Context(), []Grant{approved}); err != nil {
		t.Fatal(err)
	}
	anchor, err := openGuard(t.Context(), p.guardPath, p.config, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer anchor.close()
	grant := spend.Grant{SchemaVersion: version, Pool: p.config.Pool, Launch: approved.Launch, Route: "/v1/responses", Model: approved.Quote.Model, CredentialSHA256: approved.CredentialSHA256, RequestSHA256: contracts.SHA256(body), RequestBytes: len(body), PricingBasisSHA256: approved.Quote.PricingEvidenceSHA256, WorstCaseMicroUSD: 2, NotBefore: approved.NotBefore, ExpiresAt: approved.Quote.ExpiresAt}
	if _, err := spend.ReserveBrokerDispatch(t.Context(), p.path, p.config.stateDirectory(), grant, anchor.advanceLedger); err != nil {
		t.Fatal(err)
	}
}

func TestAPFSUpgradePreservesNonemptyPool(t *testing.T) {
	p, state := testPolicy(t, 4)
	uid := uint32(os.Geteuid()) + 1
	acl := func(*os.File) bool { return true }
	legacy, err := OpenDedicated(t.Context(), state, p.guardPath, uid, acl, acl)
	if err != nil {
		t.Fatal(err)
	}
	before := saveState(t, state)
	reserveSynthetic(t, legacy, uid)
	m, err := legacy.CaptureMigration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	openMapped := func(record *DirectoryMigration) (*Policy, error) {
		return OpenAPFS(t.Context(), state, p.guardPath, uid, acl, acl, record)
	}
	if _, err = openMapped(nil); err == nil {
		t.Fatal("legacy funding without mapping")
	}
	next, err := openMapped(&m)
	if err != nil {
		t.Fatal(err)
	}
	if report, err := next.Budget(t.Context(), uid, nil); err != nil || report.Lifetime != 4 || report.Reserved != 2 {
		t.Fatalf("budget changed after upgrade: %#v, %v", report, err)
	}
	for name, change := range map[string]func(*DirectoryMigration){
		"state":   func(v *DirectoryMigration) { v.State = m.Guard },
		"guard":   func(v *DirectoryMigration) { v.Guard = m.State },
		"closure": func(v *DirectoryMigration) { v.Closure = m.State },
		"legacy":  func(v *DirectoryMigration) { v.LegacyClosure = m.State },
		"owner":   func(v *DirectoryMigration) { v.ControllerUID++ },
		"vault":   func(v *DirectoryMigration) { v.Vault = "login" },
		"config":  func(v *DirectoryMigration) { v.ConfigSHA256 = m.State },
		"path":    func(v *DirectoryMigration) { v.StatePath = m.GuardPath },
	} {
		v := m
		change(&v)
		if _, err := openMapped(&v); err == nil {
			t.Errorf("accepted altered %s", name)
		}
	}
	closure := filepath.Join(p.guardPath, ClosedLaunchDirectory)
	if err = os.Rename(closure, closure+".original"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(closure, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = next.Budget(t.Context(), uid, nil); err == nil {
		t.Fatal("accepted replacement closure directory")
	}
	if err = os.Rename(closure, closure+".replacement"); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(closure+".original", closure); err != nil {
		t.Fatal(err)
	}
	if _, err = openMapped(&m); err != nil {
		t.Fatal(err)
	}
	before.restore(t, state)
	if _, err = openMapped(&m); err == nil {
		t.Fatal("accepted stale state")
	}
	if _, err = legacy.CaptureMigration(t.Context()); err == nil {
		t.Fatal("recaptured stale checkpoint")
	}
}

func TestFreshAPFSRejectsCopiedRoots(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state, guard := filepath.Join(root, "state"), filepath.Join(root, "guard")
	for _, dir := range []string{state, guard} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := InitializeAPFS(state, guard, 4); err != nil {
		t.Fatal(err)
	}
	uid := uint32(os.Geteuid()) + 1
	acl := func(*os.File) bool { return true }
	openFresh := func() (*Policy, error) { return OpenAPFS(t.Context(), state, guard, uid, acl, acl, nil) }
	p, err := openFresh()
	if err != nil {
		t.Fatal(err)
	}
	reserveSynthetic(t, p, uid)
	if _, err := openFresh(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{state, guard} {
		if err := os.Rename(dir, dir+".original"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.CopyFS(dir, os.DirFS(dir+".original")); err != nil {
			t.Fatal(err)
		}
		// Restore the original private modes so permissions cannot explain refusal.
		if err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				return os.Chmod(path, 0700)
			}
			return os.Chmod(path, 0600)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := openFresh(); err == nil {
			t.Fatal("accepted copied directory", dir)
		}
		if err := os.Rename(dir, dir+".copy"); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir+".original", dir); err != nil {
			t.Fatal(err)
		}
		if _, err := openFresh(); err != nil {
			t.Fatal(err)
		}
	}
}
