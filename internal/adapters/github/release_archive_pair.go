package github

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type CandidateExecutables struct {
	FactorySHA256  string `json:"factory_sha256"`
	FactoryDSHA256 string `json:"factoryd_sha256"`
}

// CandidateArchiveExecutables derives executable pins from a private snapshot
// of the same bytes already verified by the build attestation. No archive
// member is extracted or executed.
func CandidateArchiveExecutables(ctx context.Context, verified VerifiedCandidateArchive, directory string) (CandidateExecutables, error) {
	var out CandidateExecutables
	if verified.SchemaVersion != contracts.Version || verified.Repository.Validate() != nil ||
		!revision.MatchString(verified.Revision) || !contracts.IsDigest(verified.ArchiveSHA256) || !filepath.IsAbs(directory) {
		return out, contracts.Reject(contracts.CodeInvalid, "executable pins require a verified build and its absolute download directory")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return out, err
	}
	defer root.Close()
	temp, err := os.MkdirTemp("", "factory-activation-archive-*")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(temp)
	snapshot := filepath.Join(temp, candidateArchive)
	digest, _, err := snapshotCandidateFile(ctx, root, candidateArchive, snapshot, maxCandidateArchive)
	if err != nil {
		return out, err
	}
	if digest != verified.ArchiveSHA256 {
		return out, contracts.Reject(contracts.CodeConflict, "staged archive differs from the verified build")
	}
	archive, err := os.Open(snapshot)
	if err != nil {
		return out, err
	}
	defer archive.Close()
	return readCandidateExecutables(ctx, archive, verified.Revision)
}

func readCandidateExecutables(ctx context.Context, compressed io.Reader, expectedRevision string) (CandidateExecutables, error) {
	var out CandidateExecutables
	invalid := func() error {
		return contracts.Reject(contracts.CodeConflict, "archive inventory or executable identity differs from the verified release")
	}
	gzipReader, err := gzip.NewReader(compressed)
	if err != nil {
		return CandidateExecutables{}, invalid()
	}
	defer gzipReader.Close()
	const (
		maxArchiveUncompressed = 512 << 20
		maxExecutable          = 128 << 20
		maxMembers             = 2000
		maxChecksums           = 256 << 10
	)
	bounded := &io.LimitedReader{R: gzipReader, N: maxArchiveUncompressed + 1}
	archive := tar.NewReader(bounded)
	seen := make(map[string]bool)
	var contentRevision, sumText string
	for {
		if err := ctx.Err(); err != nil {
			return CandidateExecutables{}, err
		}
		entry, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil || len(seen) == maxMembers {
			return CandidateExecutables{}, invalid()
		}
		name := entry.Name
		if entry.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		if !fs.ValidPath(name) || name == "." || strings.Contains(name, "\\") || seen[name] ||
			(entry.Typeflag != tar.TypeDir && entry.Typeflag != tar.TypeReg) {
			return CandidateExecutables{}, invalid()
		}
		seen[name] = true

		switch name {
		case "REVISION", "SHA256SUMS":
			if entry.Typeflag != tar.TypeReg || entry.Size < 1 || entry.Size > maxChecksums {
				return CandidateExecutables{}, invalid()
			}
			data, err := io.ReadAll(archive)
			if err != nil {
				return CandidateExecutables{}, invalid()
			}
			if name == "REVISION" {
				contentRevision = string(data)
			} else {
				sumText = string(data)
			}
		case "bin/factory", "bin/factoryd":
			if entry.Typeflag != tar.TypeReg || entry.Mode != 0755 || entry.Size < 1 || entry.Size > maxExecutable {
				return CandidateExecutables{}, invalid()
			}
			hash := sha256.New()
			size, err := io.Copy(hash, archive)
			if err != nil || size != entry.Size {
				return CandidateExecutables{}, invalid()
			}
			digest := hex.EncodeToString(hash.Sum(nil))
			if name == "bin/factory" {
				out.FactorySHA256 = digest
			} else {
				out.FactoryDSHA256 = digest
			}
		}
	}
	// Read through the compressor trailer to verify its checksum and count
	// padding against the total decompression limit.
	if _, err := io.Copy(io.Discard, bounded); err != nil || bounded.N <= 0 ||
		contentRevision != expectedRevision+"\n" || !matchesArchivePairChecksums(out, sumText, contentRevision) {
		return CandidateExecutables{}, invalid()
	}
	return out, nil
}

func matchesArchivePairChecksums(pair CandidateExecutables, checksumText, revisionText string) bool {
	expected := map[string]string{
		"bin/factory": pair.FactorySHA256, "bin/factoryd": pair.FactoryDSHA256, "REVISION": contracts.SHA256([]byte(revisionText)),
	}
	for _, line := range strings.Split(strings.TrimSuffix(checksumText, "\n"), "\n") {
		digest, path, ok := strings.Cut(line, "  ")
		if !ok || !contracts.IsDigest(digest) || !fs.ValidPath(path) {
			return false
		}
		if value, pinned := expected[path]; pinned {
			if value == "" || value != digest {
				return false
			}
			expected[path] = ""
			// Keep the key so a duplicate entry is rejected.
		}
	}
	for _, value := range expected {
		if value != "" {
			return false
		}
	}
	return pair.FactorySHA256 != "" && pair.FactoryDSHA256 != ""
}
