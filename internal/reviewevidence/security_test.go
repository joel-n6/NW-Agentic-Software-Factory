package reviewevidence

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestInspectSecurityMatchesExactPinsAndSealedFindings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*SecurityTarget, *string, *string)
		match  bool
	}{
		{"exact scan", nil, true},
		{"wrong review revision", func(t *SecurityTarget, _, _ *string) { t.Head = "1234" }, false},
		{"changed findings", func(_ *SecurityTarget, _, findings *string) { *findings += " " }, false},
		{"wrong producer", func(t *SecurityTarget, _, _ *string) { t.Producer = "0.2.0" }, false},
		{"different manifest bytes", func(t *SecurityTarget, _, _ *string) {
			t.ManifestSHA256 = contracts.SHA256([]byte("changed manifest"))
		}, false},
		{"external artifact path", func(t *SecurityTarget, manifest, _ *string) {
			*manifest = strings.ReplaceAll(*manifest, "findings.json", "../findings.json")
			t.ManifestSHA256 = contracts.SHA256([]byte(*manifest))
		}, false},
		{"incomplete scan", func(t *SecurityTarget, manifest, _ *string) {
			*manifest = strings.Replace(*manifest, `"status":"completed"`, `"status":"failed"`, 1)
			t.ManifestSHA256 = contracts.SHA256([]byte(*manifest))
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			base, head := contracts.SHA256([]byte("base")), contracts.SHA256([]byte("head"))
			findings := `{"schemaVersion":"1.0","documentType":"codex-security.findings","scanId":"synthetic","findings":[]}`
			manifest := fmt.Sprintf(`{"schemaVersion":"1.0","documentType":"codex-security.scan-manifest","scan":{
				"id":"synthetic","status":"completed","mode":"branch_diff","startedAt":"2026-12-06T10:00:00Z",
				"completedAt":"2026-12-06T10:05:00Z","producer":{"name":"codex-security-plugin","version":"0.1.95"},
				"target":{"kind":"git_diff","baseRevision":%q,"headRevision":%q,"snapshotDigest":%q},
				"findingsRef":"findings.json","artifacts":[{"path":"findings.json","mediaType":"application/json","sha256":%q}],
				"scope":{"limitations":["static"]},"review":{"excludedPaths":[]}}}`, base, head,
				"codex-security-snapshot/v1:sha256:"+contracts.SHA256([]byte("snapshot")), contracts.SHA256([]byte(findings)))
			target := SecurityTarget{Directory: dir, Base: base, Head: head, Producer: "0.1.95",
				ManifestSHA256: contracts.SHA256([]byte(manifest))}
			if tc.change != nil {
				tc.change(&target, &manifest, &findings)
			}
			for name, content := range map[string]string{"scan-manifest.json": manifest, "findings.json": findings} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			out, err := InspectSecurity(target)
			if !tc.match {
				if err == nil || out.State != "" {
					t.Fatalf("wrong evidence accepted: %+v", out)
				}
				return
			}
			if err != nil || out.State != "evidence_matched" || out.Findings != 0 || out.Limitations != 1 || out.Head != head {
				t.Fatalf("valid evidence not matched: %+v, %v", out, err)
			}
		})
	}
}
