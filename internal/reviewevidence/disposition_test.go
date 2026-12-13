package reviewevidence

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestDispositionBindsBothReviewsToOneConfiguredPull(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	privateDir := func() string {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	write := func(dir, name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	base, head := contracts.SHA256([]byte("base")), contracts.SHA256([]byte("head"))
	target := LocalReviewTarget{
		Pull: PullIdentity{Scope: contracts.Scope{ProjectID: "fixture", RepositoryID: "release", SourceID: "native"},
			Base: base, Head: head, PullID: 400, PullNumber: 2},
		Repository:    contracts.PublicGitHubRepository{Owner: "fixture", Name: "release", ID: 100},
		Settings:      contracts.SHA256([]byte("settings")),
		Authority:     contracts.LocalReviewAuthority{Principal: "operator", PublicKey: base64.StdEncoding.EncodeToString(public)},
		CodeDirectory: privateDir(), SecurityDirectory: privateDir(),
	}
	now := time.Date(2026, 12, 6, 10, 30, 0, 0, time.UTC)
	log := "OpenAI Codex v0.1.0\nmodel: fixture\nsandbox: read-only\napproval: never\nsession id: fixture\nuser\n"
	start := fmt.Sprintf(`{"base":%q,"head":%q,"version":"0.1.0","model":"fixture","approval":"never","sandbox":"read-only","clean_before":true}`, base, head)
	end := fmt.Sprintf(`{"base":%q,"head":%q,"clean_after":true,"review_log_sha256":%q}`, base, head, contracts.SHA256([]byte(log)))
	for name, data := range map[string]string{"provenance.json": start, "verify-after.json": end, "status": "0\n", "review.log": log} {
		write(target.CodeDirectory, name, []byte(data))
	}
	findings := `{"schemaVersion":"1.0","documentType":"codex-security.findings","scanId":"fixture","findings":[]}`
	manifest := fmt.Sprintf(`{"schemaVersion":"1.0","documentType":"codex-security.scan-manifest","scan":{
		"id":"fixture","status":"completed","mode":"branch_diff","startedAt":"2026-12-06T10:00:00Z",
		"completedAt":"2026-12-06T10:05:00Z","producer":{"name":"codex-security-plugin","version":"0.1.95"},
		"target":{"kind":"git_diff","baseRevision":%q,"headRevision":%q,"snapshotDigest":%q},
		"findingsRef":"findings.json","artifacts":[{"path":"findings.json","mediaType":"application/json","sha256":%q}],
		"scope":{"limitations":[]},"review":{"excludedPaths":[]}}}`, base, head,
		"codex-security-snapshot/v1:sha256:"+contracts.SHA256([]byte("snapshot")), contracts.SHA256([]byte(findings)))
	write(target.SecurityDirectory, "scan-manifest.json", []byte(manifest))
	write(target.SecurityDirectory, "findings.json", []byte(findings))

	var input DispositionInput
	input.Pull = target.Pull
	input.Code.Version, input.Security.Version = "0.1.0", "0.1.95"
	input.Code.ProvenanceSHA256, input.Code.CompletionSHA256 = contracts.SHA256([]byte(start)), contracts.SHA256([]byte(end))
	input.Security.ManifestSHA256 = contracts.SHA256([]byte(manifest))
	input.Code.Disposition = ReviewDisposition{Outcome: "accepted", NotesSHA256: contracts.SHA256([]byte("code notes"))}
	input.Security.Disposition = ReviewDisposition{Outcome: "accepted", NotesSHA256: contracts.SHA256([]byte("security notes"))}
	dir := privateDir()
	signed := func(input DispositionInput) {
		t.Helper()
		statement, err := PrepareDisposition(target, input, now)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(statement)
		if err != nil {
			t.Fatal(err)
		}
		write(dir, "disposition.json", raw)
		write(dir, "disposition.sig", ed25519.Sign(private, raw))
	}
	signed(input)
	out, err := VerifyDisposition(target, dir, now)
	if err != nil || out.State != "both_reviews_accepted" || out.Code.Head != head || out.Security.Head != head {
		t.Fatalf("exact signed disposition was rejected: %+v, %v", out, err)
	}
	for _, update := range []func(*LocalReviewTarget){
		func(t *LocalReviewTarget) { t.Pull.PullID++ },
		func(t *LocalReviewTarget) { t.Pull.Head = "f00" },
		func(t *LocalReviewTarget) { t.Repository.ID++ },
		func(t *LocalReviewTarget) { t.Settings = contracts.SHA256([]byte("changed settings")) },
		func(t *LocalReviewTarget) { t.Authority.Principal = "other-operator" },
	} {
		foreign := target
		update(&foreign)
		if _, err := VerifyDisposition(foreign, dir, now); err == nil {
			t.Fatal("disposition replayed under a different identity")
		}
	}
	t.Run("live hosted receipt", func(t *testing.T) {
		old := target
		defer func() { target = old }()
		target.SecurityDirectory = ""
		h := contracts.HostedSecurity{Repository: target.Repository, Pull: target.Pull, CompletedAt: now, Outcome: "no_issues_reported", SummaryDigest: contracts.SHA256([]byte("summary")), ReceiptDigest: contracts.SHA256([]byte("receipt"))}
		target.Hosted = &h
		alt := input
		alt.Security.Hosted = &h
		alt.Security.Version = "codex-connector-v1"
		if _, err := PrepareDisposition(target, alt, now); err == nil {
			t.Fatal("accepted mixed sources")
		}
		alt.Security.ManifestSHA256 = ""
		signed(alt)
		if got, err := VerifyDisposition(target, dir, now); err != nil || got.Hosted == nil || got.State != "both_reviews_accepted" {
			t.Fatalf("hosted verification: %v", err)
		}
		if _, err := VerifyDisposition(old, dir, now); err == nil {
			t.Fatal("accepted without fresh readback")
		}
		h.ReceiptDigest = contracts.SHA256([]byte("changed"))
		if _, err := VerifyDisposition(target, dir, now); err == nil {
			t.Fatal("accepted changed live receipt")
		}
	})
	input.Security.Disposition.Outcome = "changes_required"
	signed(input)
	out, err = VerifyDisposition(target, dir, now)
	if err != nil || out.State != "hold" {
		t.Fatalf("a signed rejection did not hold the gate: %+v, %v", out, err)
	}
	write(dir, "disposition.sig", make([]byte, ed25519.SignatureSize))
	if _, err := VerifyDisposition(target, dir, now); err == nil {
		t.Fatal("forged signature accepted")
	}
	signed(input)
	write(target.SecurityDirectory, "findings.json", []byte(findings+"\n"))
	if _, err := VerifyDisposition(target, dir, now); err == nil {
		t.Fatal("signed disposition concealed changed evidence")
	}
}
