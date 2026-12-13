//go:build darwin && cgo

package brokerpolicy

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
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

func TestRemountChecksAllLegacyPinsAndReservedSpend(t *testing.T) {
	p, state := testPolicy(t, 4)
	uid := uint32(os.Geteuid()) + 1
	acl := func(*os.File) bool { return true }
	legacy, err := OpenDedicated(t.Context(), state, p.guardPath, uid, acl, acl)
	if err != nil {
		t.Fatal(err)
	}
	reserveSynthetic(t, legacy, uid)
	s, err := os.OpenRoot(state)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	g, err := os.OpenRoot(p.guardPath)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	var cfg configuration
	var cp checkpoint
	if readJSON(s, configName, &cfg) != nil || readJSON(g, guardName, &cp) != nil {
		t.Fatal("read fixture")
	}
	// Encode a synthetic previous mount in this disposable fixture only.
	const previous = 42
	pin := func(path string) string {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return contracts.SHA256([]byte(fmt.Sprintf("factory-spend-dir-v1/%d/%d", previous, info.Sys().(*syscall.Stat_t).Ino)))
	}
	cfg.DirectorySHA256 = pin(state)
	cfg.GuardDirectorySHA256 = pin(p.guardPath)
	cp.ClosureDirectorySHA256 = pin(filepath.Join(p.guardPath, ClosedLaunchDirectory))
	cp.ConfigSHA256, err = contracts.Digest(cfg)
	if err != nil || publish(s, configName, cfg, false) != nil || publish(g, guardName, cp, false) != nil {
		t.Fatal("write fixture")
	}
	inspect := func(device uint32) (RemountPlan, error) {
		return InspectRemount(t.Context(), state, p.guardPath, uid, device, acl, acl)
	}
	if _, err = inspect(previous + 1); err == nil {
		t.Fatal("incorrect prior device")
	}
	if _, err = OpenDedicated(t.Context(), state, p.guardPath, uid, acl, acl); err == nil {
		t.Fatal("stale legacy pins accepted")
	}
	plan, err := inspect(previous)
	if err != nil {
		t.Fatal(err)
	}
	next, err := OpenAPFS(t.Context(), state, p.guardPath, uid, acl, acl, &plan.Mapping)
	if err != nil {
		t.Fatal(err)
	}
	if report, err := next.Budget(t.Context(), uid, nil); err != nil || report.Lifetime != 4 || report.Reserved != 2 {
		t.Fatal("changed spend", err)
	}
	for _, field := range []*string{&cfg.DirectorySHA256, &cfg.GuardDirectorySHA256, &cp.ClosureDirectorySHA256, &cp.LedgerSHA256, &cp.ApprovalsSHA256} {
		old := *field
		*field = contracts.SHA256([]byte("mismatch"))
		cp.ConfigSHA256, err = contracts.Digest(cfg)
		if err != nil || publish(s, configName, cfg, false) != nil || publish(g, guardName, cp, false) != nil {
			t.Fatal("alter fixture")
		}
		if _, err = inspect(previous); err == nil {
			t.Fatal("accepted inconsistent record")
		}
		*field = old
	}
}
