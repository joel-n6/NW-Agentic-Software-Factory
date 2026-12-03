package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

func TestPrepareFundedEnrollmentCLI(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	release, journal, child := filepath.Join(home, "release"), filepath.Join(home, "worker"), filepath.Join(home, "child")
	for _, path := range []string{release, journal, child} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pool, err := spend.Init(child, 4)
	if err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(child, "reservations.json")
	before, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatal(err)
	}
	launch := fundedProjectionLaunch(t)
	basis := spend.FundedPublicTaskPriceBasis{
		SchemaVersion: contracts.Version, Model: contracts.PublicTaskLunaModel, ServiceTier: "default", Region: "global-or-regional-upper",
		ContextBand: "full-context", MaxInputTokens: 1_050_000, InputMicroUSDPerMillion: 2, CacheWriteMicroUSDPerMillion: 3,
		OutputMicroUSDPerMillion: 4, SourceEvidenceSHA256: contracts.SHA256([]byte("synthetic tariff")), ExpiresAt: launch.Deadline.Add(time.Minute),
	}
	putJSON(t, filepath.Join(release, "task-launch.json"), launch, 0o400)
	putJSON(t, filepath.Join(release, "task-price-basis.json"), basis, 0o400)
	poolFile := filepath.Join(home, "pool.json")
	putJSON(t, poolFile, pool, 0o600)
	route, issuer := []byte("sealed synthetic gateway route"), []byte("sealed synthetic trust policy")
	for name, raw := range map[string][]byte{"route.yaml": route, "roots.pem": issuer} {
		if err := os.WriteFile(filepath.Join(release, name), raw, 0o400); err != nil {
			t.Fatal(err)
		}
	}
	bearer := contracts.SHA256([]byte("local synthetic launch bearer"))
	args := []string{"prepare-funded-enrollment", "--release-dir", release, "--worker-state", journal,
		"--child-pool", poolFile, "--credential-sha256", bearer}
	out, stderr, err := spendCLI(t, home, args...)
	var enrollment spend.PendingEnrollment
	if err != nil || len(stderr) != 0 || json.Unmarshal(out, &enrollment) != nil {
		t.Fatalf("prepare enrollment returned stderr %q and %v", stderr, err)
	}
	projected, err := spend.ReviewPublicTask(*launch.PublicTask)
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := launch.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	journalSHA, err := worker.JournalID(journal)
	if err != nil {
		t.Fatal(err)
	}
	if enrollment.FundedPublicTask == nil || enrollment.FundedPublicTask.Projection != projected || enrollment.FundedPublicTask.PriceBasis != basis ||
		enrollment.Quote == nil || enrollment.Quote.ProjectedRequestSHA256 != projected.RequestSHA256 ||
		enrollment.Quote.HostRouteSHA256 != contracts.SHA256(route) || enrollment.Quote.TLSPeerPolicySHA256 != contracts.SHA256(issuer) ||
		enrollment.Worker.JournalSHA256 != journalSHA || enrollment.Worker.RequestSHA256 != invocation.RequestDigest ||
		enrollment.Terms.Pool != pool || enrollment.Terms.WorstCaseMicroUSD != 4 ||
		enrollment.Terms.CredentialSHA256 != bearer || enrollment.Terms.Launch != launch.Ref ||
		enrollment.Terms.NotBefore != launch.IssuedAt || enrollment.Terms.ExpiresAt != launch.Deadline ||
		bytes.Contains(out, []byte(launch.PublicTask.Task.Instructions)) {
		t.Fatal("prepared enrollment did not retain exactly the selected scope and reviewed digests")
	}
	file := writeProjectionInput(t, out)
	valid, stderr, err := spendCLI(t, home, "validate-funded-enrollment", "--state", child, "--enrollment", file)
	if err != nil || len(stderr) != 0 || string(valid) != "{\"reserved_micro_usd\":4}\n" {
		t.Fatalf("prepared enrollment could not be read back against its child pool: %q, %q, %v", valid, stderr, err)
	}
	if err := os.Chmod(filepath.Join(release, "roots.pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, stderr, err = spendCLI(t, home, args...)
	if err == nil || len(out) != 0 || !bytes.Contains(stderr, []byte("sealed owner file")) {
		t.Fatalf("mutable release input produced an enrollment: %q, %v", stderr, err)
	}
	after, err := os.ReadFile(ledger)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("preparing and checking enrollment changed the child ledger: %v", err)
	}
}

func putJSON(t *testing.T, path string, value any, mode os.FileMode) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, mode); err != nil {
		t.Fatal(err)
	}
}
