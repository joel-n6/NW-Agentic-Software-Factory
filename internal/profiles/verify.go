package profiles

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Verify checks an existing private launch directory against a freshly compiled
// bundle. The caller supplies enrollment and Git pins independently of the
// stored manifest. The runner must still check the bytes it actually mounts.
func Verify(path string, bundle Bundle) (Manifest, error) {
	if bundle.manifest.Digest == "" || len(bundle.files) < 2 {
		return Manifest{}, contracts.Reject(contracts.CodeInvalid, "profile verification requires a compiled bundle")
	}
	root, err := openOutputRoot(path)
	if err != nil {
		return Manifest{}, err
	}
	defer root.Close()
	dir, err := openPrivateChild(root, bundle.manifest.Directory)
	if err != nil {
		return Manifest{}, err
	}
	defer dir.Close()

	manifest, err := manifestBytes(bundle.manifest)
	if err != nil {
		return Manifest{}, err
	}
	if err := checkProfileFile(dir, "manifest.json", manifest); err != nil {
		return Manifest{}, err
	}
	// Count the two fixed directory entries (manifest.json and skills/)
	// and the approved skill subdirectories, including when no skills are selected.
	directories := map[string]int{".": 2, "skills": len(bundle.manifest.Skills)}
	for _, f := range bundle.files {
		directories[filepath.Dir(f.path)]++
	}
	for path, count := range directories {
		if err := checkDirectorySize(dir, path, count); err != nil {
			return Manifest{}, err
		}
	}
	for _, f := range bundle.files {
		if err := checkProfileFile(dir, f.path, []byte(f.content)); err != nil {
			return Manifest{}, err
		}
	}
	return cloneManifest(bundle.manifest), nil
}

func openPrivateChild(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil || !privateDirectory(info) {
		return nil, verificationError(err)
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, verificationError(err)
	}
	actual, err := dir.Stat(".")
	if err != nil || !privateDirectory(actual) || !os.SameFile(info, actual) {
		dir.Close()
		return nil, verificationError(err)
	}
	return dir, nil
}

func checkDirectorySize(root *os.Root, path string, count int) error {
	dir, err := openPrivateChild(root, path)
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := dir.Open(".")
	if err != nil {
		return verificationError(err)
	}
	defer f.Close()
	names, err := f.Readdirnames(count + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return verificationError(err)
	}
	if len(names) != count {
		return verificationError(nil)
	}
	return nil
}

func checkProfileFile(dir *os.Root, path string, expected []byte) error {
	info, err := dir.Lstat(path)
	if err != nil || info.Mode() != 0o400 || info.Size() != int64(len(expected)) {
		return verificationError(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		return verificationError(nil)
	}
	f, err := dir.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return verificationError(err)
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || actual.Mode() != 0o400 {
		return verificationError(err)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(len(expected))+1))
	if err != nil || !bytes.Equal(data, expected) {
		return verificationError(err)
	}
	return nil
}

func verificationError(err error) error {
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return contracts.WithCause(contracts.CodeUnknown, "could not verify the prepared launch directory", err)
	}
	return contracts.Reject(contracts.CodeConflict, "prepared files or directory entries differ from the reviewed launch profile")
}
