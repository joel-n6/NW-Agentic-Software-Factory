package github

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestAttestedArchivePinsExactExecutables(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		valid    bool
	}{
		{"match", true}, {"changed-snapshot", false}, {"incorrect-revision", false}, {"incorrect-checksum", false},
		{"missing-checksum", false}, {"duplicate", false}, {"nonregular-executable", false}, {"traversal", false},
		{"invalid-trailer", false},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			factory, daemon := "factory binary", "factoryd binary"
			releaseRevision := headSHA + "\n"
			pair := CandidateExecutables{FactorySHA256: contracts.SHA256([]byte(factory)), FactoryDSHA256: contracts.SHA256([]byte(daemon))}
			bodyRevision, hash := releaseRevision, pair.FactoryDSHA256
			if tc.scenario == "incorrect-revision" {
				bodyRevision = newSHA + "\n"
			}
			if tc.scenario == "incorrect-checksum" {
				hash = pair.FactorySHA256
			}
			checksums := fmt.Sprintf("%s  REVISION\n%s  bin/factory\n", contracts.SHA256([]byte(bodyRevision)), pair.FactorySHA256)
			if tc.scenario != "missing-checksum" {
				checksums += fmt.Sprintf("%s  bin/factoryd\n", hash)
			}
			var raw bytes.Buffer
			zip := gzip.NewWriter(&raw)
			archive := tar.NewWriter(zip)
			write := func(name, body string, mode int64, kind byte) {
				t.Helper()
				entry := &tar.Header{Name: name, Typeflag: kind, Mode: mode, Size: int64(len(body))}
				if kind == tar.TypeSymlink {
					entry.Linkname = "factory"
				}
				if err := archive.WriteHeader(entry); err != nil {
					t.Fatal(err)
				}
				if _, err := archive.Write([]byte(body)); err != nil {
					t.Fatal(err)
				}
			}
			write("REVISION", bodyRevision, 0644, tar.TypeReg)
			write("SHA256SUMS", checksums, 0644, tar.TypeReg)
			write("bin/", "", 0755, tar.TypeDir)
			write("bin/factory", factory, 0755, tar.TypeReg)
			if tc.scenario == "nonregular-executable" {
				write("bin/factoryd", "", 0755, tar.TypeSymlink)
			} else {
				write("bin/factoryd", daemon, 0755, tar.TypeReg)
			}
			if tc.scenario == "duplicate" {
				write("bin/factory", factory, 0755, tar.TypeReg)
			}
			if tc.scenario == "traversal" {
				write("bin/../../other", "", 0644, tar.TypeReg)
			}
			if err := archive.Close(); err != nil {
				t.Fatal(err)
			}
			if err := zip.Close(); err != nil {
				t.Fatal(err)
			}
			body := raw.Bytes()
			if tc.scenario == "invalid-trailer" {
				body[len(body)-5] ^= 1
			}
			directory := t.TempDir()
			if err := os.WriteFile(filepath.Join(directory, candidateArchive), body, 0600); err != nil {
				t.Fatal(err)
			}
			verified := VerifiedCandidateArchive{SchemaVersion: contracts.Version, Revision: headSHA,
				Repository:    contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 400},
				ArchiveSHA256: contracts.SHA256(body)}
			if tc.scenario == "changed-snapshot" {
				verified.ArchiveSHA256 = contracts.SHA256([]byte("different attested archive"))
			}
			got, err := CandidateArchiveExecutables(t.Context(), verified, directory)
			if tc.valid {
				if err != nil || got != pair {
					t.Fatalf("pair was not derived from the pinned archive: %+v %v", got, err)
				}
			} else if err == nil || got != (CandidateExecutables{}) {
				t.Fatalf("inconsistent archive or pins produced an activation plan: %+v %v", got, err)
			}
		})
	}
}
