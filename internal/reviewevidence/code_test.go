package reviewevidence

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestInspectCodeChecksReadOnlyCaptureAndExactRevision(t *testing.T) {
	for _, tc := range []struct {
		name       string
		change     func(capture map[string]string)
		wrongHead  bool
		oldReceipt bool
	}{
		{name: "valid capture"},
		{name: "different head", wrongHead: true},
		{name: "changed receipt", oldReceipt: true},
		{name: "failed CLI exit", change: func(f map[string]string) { f["status"] = "1\n" }},
		{name: "replaced transcript", change: func(f map[string]string) { f["review.log"] += "extra\n" }},
		{name: "different sandbox receipt", change: func(f map[string]string) {
			f["provenance.json"] = strings.Replace(f["provenance.json"], "read-only", "workspace-write", 1)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			base, head := contracts.SHA256([]byte("base")), contracts.SHA256([]byte("head"))
			log := "OpenAI Codex v0.174.0-alpha.17\n--------\nmodel: gpt-6-astra\napproval: never\nsandbox: read-only\n" +
				"session id: fixture-session\n--------\nuser\nReview the change.\ncodex\nFixture report.\n"
			files := map[string]string{
				"review.log": log,
				"status":     "0\n",
				"provenance.json": fmt.Sprintf(`{"base":%q,"head":%q,"version":"0.174.0-alpha.17",
					"model":"gpt-6-astra","approval":"never","sandbox":"read-only","clean_before":true}`, base, head),
				"verify-after.json": fmt.Sprintf(`{"base":%q,"head":%q,"clean_after":true,"review_log_sha256":%q}`,
					base, head, contracts.SHA256([]byte(log))),
			}
			if tc.change != nil {
				tc.change(files)
			}
			target := CodeTarget{Directory: dir, Base: base, Head: head, Version: "0.174.0-alpha.17",
				ProvenanceSHA256: contracts.SHA256([]byte(files["provenance.json"])),
				CompletionSHA256: contracts.SHA256([]byte(files["verify-after.json"]))}
			if tc.wrongHead {
				target.Head = "734aa"
			}
			if tc.oldReceipt {
				target.CompletionSHA256 = contracts.SHA256([]byte("older completion"))
			}
			for name, data := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			evidence, err := InspectCode(target)
			if tc.name != "valid capture" {
				if err == nil || evidence.State != "" {
					t.Fatalf("unexpected evidence for incompatible capture: %+v", evidence)
				}
				return
			}
			if err != nil || evidence.State != "evidence_matched" || evidence.SessionID != "fixture-session" ||
				evidence.Head != head || evidence.LogSHA256 != contracts.SHA256([]byte(log)) {
				t.Fatalf("expected exact review capture: %+v, %v", evidence, err)
			}
			criteria := []byte("Review the change.")
			if err := os.WriteFile(filepath.Join(dir, "criteria.txt"), criteria, 0600); err != nil {
				t.Fatal(err)
			}
			scope := LocalReviewTarget{Pull: PullIdentity{Base: base, Head: head}, RequireAcceptance: true, AcceptanceDirectory: dir}
			a := &AcceptanceReview{Version: target.Version, ProvenanceSHA256: target.ProvenanceSHA256, CompletionSHA256: target.CompletionSHA256, CriteriaSHA256: contracts.SHA256(criteria), Disposition: ReviewDisposition{Outcome: "accepted", NotesSHA256: contracts.SHA256([]byte("notes"))}}
			if verifyAcceptance(scope, a, evidence) == nil {
				t.Fatal("reused reviewer")
			}
			other := CodeEvidence{SessionID: "another-session", LogSHA256: contracts.SHA256([]byte("other"))}
			if err := verifyAcceptance(scope, a, other); err != nil {
				t.Fatal(err)
			}
			if verifyAcceptance(scope, nil, other) == nil {
				t.Fatal("missing acceptance")
			}
			a.CriteriaSHA256 = contracts.SHA256([]byte("changed"))
			if verifyAcceptance(scope, a, other) == nil {
				t.Fatal("substituted criteria")
			}

		})
	}
}
