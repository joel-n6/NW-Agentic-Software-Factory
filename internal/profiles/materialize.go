package profiles

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Materialize creates a launch-specific bundle in an existing private operator
// directory outside Git repositories. Existing or partial bundles are never
// replaced. The manifest is written last. The runner must verify every input
// and the required layout before it can use this bundle.
func Materialize(path string, bundle Bundle) (Manifest, error) {
	if bundle.manifest.Digest == "" || len(bundle.files) < 2 {
		return Manifest{}, contracts.Reject(contracts.CodeInvalid, "profile bundle must come from the compiler")
	}
	root, err := OpenOutputRoot(path)
	if err != nil {
		return Manifest{}, err
	}
	defer root.Close()

	name := bundle.manifest.Directory
	if err := root.Mkdir(name, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return Manifest{}, contracts.Reject(contracts.CodeConflict, "launch already has a profile reservation")
		}
		return Manifest{}, writeError(err)
	}
	if err := syncDirectory(root, "."); err != nil {
		return Manifest{}, writeError(err)
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return Manifest{}, writeError(err)
	}
	defer dir.Close()
	if err := writeBundle(dir, bundle); err != nil {
		return Manifest{}, writeError(err)
	}
	return cloneManifest(bundle.manifest), nil
}

// A caller can edit its receipt without mutating the compiler's sealed bundle.
func cloneManifest(manifest Manifest) Manifest {
	manifest.Capabilities = slices.Clone(manifest.Capabilities)
	manifest.Skills = slices.Clone(manifest.Skills)
	manifest.Inputs = slices.Clone(manifest.Inputs)
	manifest.Layout.ReadOnlyMounts = slices.Clone(manifest.Layout.ReadOnlyMounts)
	manifest.Layout.MaskPaths = slices.Clone(manifest.Layout.MaskPaths)
	manifest.Layout.RequiredExecOptions = slices.Clone(manifest.Layout.RequiredExecOptions)
	return manifest
}

func writeBundle(dir *os.Root, bundle Bundle) error {
	if err := dir.Mkdir("skills", 0o700); err != nil {
		return err
	}
	for _, skill := range bundle.manifest.Skills {
		if err := dir.Mkdir(filepath.Dir(skill.EffectivePath), 0o700); err != nil {
			return err
		}
	}
	for _, f := range bundle.files {
		if err := writeExclusive(dir, f.path, []byte(f.content)); err != nil {
			return err
		}
	}
	for _, skill := range bundle.manifest.Skills {
		if err := syncDirectory(dir, filepath.Dir(skill.EffectivePath)); err != nil {
			return err
		}
	}
	if err := syncDirectory(dir, "skills"); err != nil {
		return err
	}
	if err := syncDirectory(dir, "."); err != nil {
		return err
	}
	data, err := manifestBytes(bundle.manifest)
	if err != nil {
		return err
	}
	// Publish the manifest only once its complete bytes are durable.
	const staged = ".manifest.pending"
	if err := writeExclusive(dir, staged, data); err != nil {
		return err
	}
	if err := dir.Link(staged, "manifest.json"); err != nil {
		return err
	}
	if err := dir.Remove(staged); err != nil {
		return err
	}
	return syncDirectory(dir, ".")
}

func manifestBytes(manifest Manifest) ([]byte, error) {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// OpenOutputRoot pins an existing private output directory outside repositories
// and harness settings before the caller writes any profile or plan files.
func OpenOutputRoot(path string) (*os.Root, error) {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) || path == string(filepath.Separator) {
		return nil, contracts.Reject(contracts.CodeInvalid, "profile output requires an absolute private operator directory")
	}
	info, err := os.Lstat(path)
	if err != nil || !privateDirectory(info) {
		return nil, contracts.WithCause(contracts.CodeInvalid, "profile output must be an existing owner-only directory with mode 0700", err)
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, contracts.WithCause(contracts.CodeInvalid, "cannot resolve profile output directory", err)
	}
	if err := checkAncestry(canonical); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, contracts.WithCause(contracts.CodeInvalid, "cannot open profile output directory", err)
	}
	actual, err := root.Stat(".")
	if err != nil || !privateDirectory(actual) || !os.SameFile(info, actual) {
		root.Close()
		return nil, contracts.WithCause(contracts.CodeInvalid, "profile output directory identity changed", err)
	}
	return root, nil
}

func checkAncestry(path string) error {
	for dir := path; ; dir = filepath.Dir(dir) {
		base := filepath.Base(dir)
		if strings.EqualFold(base, ".git") || strings.EqualFold(base, ".codex") || strings.EqualFold(base, ".agents") {
			return contracts.Reject(contracts.CodeInvalid, "profile output must be separate from Git and existing harness settings")
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return contracts.Reject(contracts.CodeInvalid, "profile output must be outside Git worktrees")
		} else if !errors.Is(err, os.ErrNotExist) {
			return contracts.WithCause(contracts.CodeInvalid, "cannot verify profile output ancestry", err)
		}
		// Bare repositories have HEAD and objects in the repository root.
		if _, err := os.Lstat(filepath.Join(dir, "HEAD")); err == nil {
			if _, err := os.Lstat(filepath.Join(dir, "objects")); err == nil {
				return contracts.Reject(contracts.CodeInvalid, "profile output must be outside bare Git repositories")
			} else if !errors.Is(err, os.ErrNotExist) {
				return contracts.WithCause(contracts.CodeInvalid, "cannot verify profile output ancestry", err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return contracts.WithCause(contracts.CodeInvalid, "cannot verify profile output ancestry", err)
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}

func privateDirectory(info os.FileInfo) bool {
	if info == nil || !info.IsDir() || info.Mode() != os.ModeDir|0o700 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

func writeExclusive(dir *os.Root, path string, data []byte) error {
	f, err := dir.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return errors.Join(err, f.Close())
	}
	return errors.Join(f.Sync(), f.Close())
}

func syncDirectory(dir *os.Root, path string) error {
	f, err := dir.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func writeError(err error) error {
	return contracts.WithCause(contracts.CodeUnknown, "profile materialization could not be confirmed; inspect the reserved launch directory", err)
}
