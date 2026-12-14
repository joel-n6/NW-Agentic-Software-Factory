package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

const (
	registryName         = "writable-ownership.json"
	registryLock         = "writable-ownership.lock"
	maxClaims            = 64
	maxBinary            = 512 << 20
	installedGit         = "/usr/bin/git"
	factoryModule        = "github.com/joel-n6/NW-Agentic-Software-Factory"
	factoryCLIPackage    = factoryModule + "/cmd/factory"
	factoryDaemonPackage = factoryModule + "/cmd/factoryd"
)

const DaemonInstallationProtocol = "nw-agentic-software-factory/installation-daemon/v1"

type Installation struct {
	ID                      string `json:"installation_id"`
	Factory                 string `json:"factory"`
	FactoryD                string `json:"factoryd"`
	ReleaseGenerationSHA256 string `json:"generation_sha256,omitempty"`
	root                    string
	activeSHA256            string
	rootIdentity            os.FileInfo
}

type repositoryIdentity struct {
	CommonDir string `json:"common_dir"`
	Device    uint64 `json:"device"`
	Inode     uint64 `json:"inode"`
	APFS      string `json:"apfs_identity,omitempty"`
}

type repositoryOwner struct {
	Target           repositoryIdentity `json:"target"`
	Scope            contracts.Scope    `json:"scope"`
	EpochID          string             `json:"epoch_id"`
	EnrollmentDigest string             `json:"enrollment_digest"`
	NamespaceID      string             `json:"namespace_id"`
}

type ownershipRegistry struct {
	SchemaVersion  int               `json:"schema_version"`
	InstallationID string            `json:"installation_id"`
	Owners         []repositoryOwner `json:"owners"`
}

type releaseSnapshot struct {
	file   *os.File
	size   int64
	sha256 string
}

type releasePair struct {
	cli, daemon releaseSnapshot
	revision    string
}

func (p releasePair) close() {
	for _, snapshot := range []releaseSnapshot{p.cli, p.daemon} {
		if snapshot.file != nil {
			snapshot.file.Close()
		}
	}
}

// Install creates a private installation and publishes the first verified pair.
// Fixed launchers select its immutable generation.
func Install(ctx context.Context, root, daemon string) (Installation, error) {
	var result Installation
	dir, err := privateInstallRoot(root)
	if err != nil {
		return result, err
	}
	defer dir.Close()
	file, err := dir.Open(".")
	if err != nil {
		return result, err
	}
	_, err = file.Readdirnames(1)
	file.Close()
	if !errors.Is(err, io.EOF) {
		return result, contracts.Reject(contracts.CodeConflict, "installation root must be empty and cannot be reinitialized")
	}
	self, err := os.Executable()
	if err != nil {
		return result, err
	}
	self, err = filepath.EvalSymlinks(self)
	if err != nil {
		return result, err
	}
	if !filepath.IsAbs(daemon) {
		return result, contracts.Reject(contracts.CodeInvalid, "factoryd binary must have an absolute path")
	}
	// Snapshot both inputs before initializing the root. The install then uses
	// the same private bytes whose build metadata passed validation.
	tempRoot, err := filepath.Abs(os.TempDir())
	if err != nil {
		return result, err
	}
	tempRoot, err = filepath.EvalSymlinks(tempRoot)
	if err != nil {
		return result, err
	}
	if tempRoot == root || strings.HasPrefix(tempRoot, root+string(filepath.Separator)) {
		tempRoot, err = filepath.EvalSymlinks("/tmp")
		if err != nil {
			return result, err
		}
	}
	stagePath, err := os.MkdirTemp(tempRoot, "factory-install-")
	if err != nil {
		return result, err
	}
	defer os.Remove(stagePath)
	stage, err := privateInstallRoot(stagePath)
	if err != nil {
		return result, err
	}
	defer stage.Close()
	defer stage.Remove("factory")
	defer stage.Remove("factoryd")
	pair, err := stageInstallPair(self, daemon, stage)
	defer pair.close()
	if err != nil {
		return result, err
	}
	if _, err := gitWithTempDir(ctx, installedGit, root, tempRoot, "rev-parse", "--git-dir"); err == nil {
		return result, contracts.Reject(contracts.CodeInvalid, "install outside Git repositories")
	}
	var id [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		return result, err
	}
	result = Installation{root: root, ID: hex.EncodeToString(id[:]),
		Factory: filepath.Join(root, "bin", "factory"), FactoryD: filepath.Join(root, "bin", "factoryd")}
	// A partial initialization stays fenced. Only an empty private directory
	// can be initialized, never an existing installation with missing state.
	lock, err := dir.OpenFile(registryLock, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return result, contracts.Reject(contracts.CodeConflict, "installation already initialized or unavailable")
	}
	defer lock.Close()
	if err := saveRegistry(dir, lock, ownershipRegistry{contracts.Version, result.ID, []repositoryOwner{}}); err != nil {
		return result, err
	}
	if err := initializeDraftJournal(dir, result.ID); err != nil {
		return result, err
	}
	generation, err := initializeRelease(dir, result.ID, pair)
	result.ReleaseGenerationSHA256 = generation.GenerationSHA256
	return result, err
}

func stageInstallPair(cli, daemon string, stage *os.Root) (releasePair, error) {
	var pair releasePair
	var err error
	pair.daemon, err = snapshotRelease(daemon, stage, "factoryd")
	if err != nil {
		return pair, err
	}
	pair.cli, err = snapshotRelease(cli, stage, "factory")
	if err != nil {
		return pair, err
	}
	pair.revision, err = verifyReleasePair(pair)
	return pair, err
}

func verifyReleasePair(pair releasePair) (string, error) {
	daemonBuild, err := verifyDaemon(pair.daemon.file, pair.daemon.size)
	if err != nil {
		return "", err
	}
	cliBuild, err := buildinfo.Read(pair.cli.file)
	if err != nil || cliBuild.Path != factoryCLIPackage {
		return "", contracts.Reject(contracts.CodeInvalid, "factory must be a compatible release binary")
	}
	if err := verifyInstallPair(cliBuild, daemonBuild); err != nil {
		return "", err
	}
	if !hasReleaseMarker(pair.cli.file, pair.cli.size, releaseProtocol) ||
		!hasReleaseMarker(pair.daemon.file, pair.daemon.size, releaseProtocol) {
		return "", contracts.Reject(contracts.CodeInvalid, "both executables must support installation release generations")
	}
	return cleanReleaseRevision(cliBuild), nil
}

func cleanReleaseRevision(build *buildinfo.BuildInfo) string {
	settings := buildSettings(build)
	if settings["vcs.modified"] != "false" {
		return ""
	}
	return settings["vcs.revision"]
}

func snapshotRelease(path string, root *os.Root, name string) (releaseSnapshot, error) {
	source, info, err := openReleaseBinary(path)
	if err != nil {
		return releaseSnapshot{}, err
	}
	defer source.Close()
	staged, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o500)
	if err != nil {
		return releaseSnapshot{}, err
	}
	hash := sha256.New()
	if err := copyRelease(io.MultiWriter(staged, hash), source, info.Size()); err != nil {
		staged.Close()
		return releaseSnapshot{}, err
	}
	return releaseSnapshot{file: staged, size: info.Size(), sha256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func copyRelease(out io.Writer, in io.Reader, size int64) error {
	n, err := io.Copy(out, io.LimitReader(in, maxBinary+1))
	if err != nil {
		return err
	}
	if n != size {
		return contracts.Reject(contracts.CodeInvalid, "release binary size changed while copying")
	}
	return nil
}

func openReleaseBinary(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o100 == 0 || info.Size() <= 0 || info.Size() > maxBinary {
		f.Close()
		return nil, nil, contracts.Reject(contracts.CodeInvalid, "release binary must be a bounded regular executable")
	}
	return f, info, nil
}

func buildSettings(build *buildinfo.BuildInfo) map[string]string {
	settings := make(map[string]string, len(build.Settings))
	for _, setting := range build.Settings {
		settings[setting.Key] = setting.Value
	}
	return settings
}

func verifyInstallPair(cli, daemon *buildinfo.BuildInfo) error {
	cliSettings, daemonSettings := buildSettings(cli), buildSettings(daemon)
	if cliSettings["GOOS"] != runtime.GOOS || cliSettings["GOARCH"] != runtime.GOARCH {
		return contracts.Reject(contracts.CodeInvalid, "installed factory targets a different host platform")
	}
	if cli.GoVersion != daemon.GoVersion || cli.Main.Path != factoryModule || daemon.Main.Path != factoryModule ||
		cli.Main.Version != daemon.Main.Version || cli.Main.Sum != daemon.Main.Sum {
		return contracts.Reject(contracts.CodeInvalid, "factory and factoryd must have matching Go and main module build metadata")
	}
	stamped := false
	for _, key := range []string{"vcs", "vcs.revision", "vcs.time", "vcs.modified"} {
		cliValue, cliPresent := cliSettings[key]
		daemonValue, daemonPresent := daemonSettings[key]
		if cliPresent != daemonPresent || cliValue != daemonValue {
			return contracts.Reject(contracts.CodeInvalid, "factory and factoryd must have matching source build metadata")
		}
		stamped = stamped || cliPresent
	}
	if stamped {
		revision, modified := cliSettings["vcs.revision"], cliSettings["vcs.modified"]
		_, revisionErr := hex.DecodeString(revision)
		_, timeErr := time.Parse(time.RFC3339Nano, cliSettings["vcs.time"])
		if cliSettings["vcs"] != "git" || revision == "" || revisionErr != nil || revision != strings.ToLower(revision) ||
			timeErr != nil || (modified != "true" && modified != "false") {
			return contracts.Reject(contracts.CodeInvalid, "factory and factoryd source build metadata is incomplete or invalid")
		}
	}
	return nil
}

// Verify the local daemon build without running a caller-selected executable.
// The package and protocol distinguish an older raw factoryd from this release.
func verifyDaemon(binary *os.File, size int64) (*buildinfo.BuildInfo, error) {
	incompatible := contracts.Reject(contracts.CodeInvalid, "factoryd must be a compatible installation-aware release binary")
	info, err := buildinfo.Read(binary)
	if err != nil || info.Path != factoryDaemonPackage {
		return nil, incompatible
	}
	target := buildSettings(info)
	if target["GOOS"] != runtime.GOOS || target["GOARCH"] != runtime.GOARCH {
		return nil, contracts.Reject(contracts.CodeInvalid, "installed factoryd targets a different host platform")
	}
	if !hasReleaseMarker(binary, size, DaemonInstallationProtocol) {
		return nil, incompatible
	}
	return info, nil
}

func hasReleaseMarker(binary *os.File, size int64, protocol string) bool {
	marker := []byte(protocol)
	const block = 64 << 10
	chunk := make([]byte, block+len(marker)-1)
	for off := int64(0); off < size; off += block {
		n, err := binary.ReadAt(chunk, off)
		if err != nil && !errors.Is(err, io.EOF) {
			return false
		}
		if bytes.Contains(chunk[:n], marker) {
			return true
		}
	}
	return false
}

func publishReleaseBinary(root *os.Root, path string, snapshot releaseSnapshot) error {
	out, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o500)
	if err != nil {
		return err
	}
	hash := sha256.New()
	err = copyRelease(io.MultiWriter(out, hash), io.NewSectionReader(snapshot.file, 0, snapshot.size), snapshot.size)
	if copyErr := errors.Join(err, out.Sync(), out.Close()); copyErr != nil {
		return copyErr
	}
	if hex.EncodeToString(hash.Sum(nil)) != snapshot.sha256 {
		return contracts.Reject(contracts.CodeInvalid, "release binary changed after validation")
	}
	return nil
}

// RunningInstallation validates the starting executable without holding a
// lifetime lease. Ordinary CLI operations and daemon serving use PinRunningInstallation.
func RunningInstallation(ctx context.Context, program string) (*Installation, error) {
	i, release, err := PinRunningInstallation(ctx, program)
	if release != nil {
		release()
	}
	return i, err
}

// PinRunningInstallation holds a shared generation lock until the caller
// finishes. Legacy and standalone invocations have no generation to pin.
func PinRunningInstallation(ctx context.Context, program string) (*Installation, func(), error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	if filepath.Base(exe) == program+"-v2" {
		return pinGenerationExecutable(ctx, exe, program)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return nil, nil, err
	}
	// A v2 executable reached through an untrusted alias lacks the immutable
	// exec pathname required to identify its original generation.
	if filepath.Base(exe) == program+"-v2" {
		return nil, nil, releaseUnavailable()
	}
	parts := strings.Split(filepath.Base(exe), "-")
	if len(parts) != 3 || parts[0] != program || !contracts.IsDigest(parts[1]) || !contracts.IsDigest(parts[2]) {
		return nil, func() {}, nil
	}
	bin := filepath.Dir(exe)
	if filepath.Base(bin) != "bin" {
		return nil, nil, unavailableOwnership()
	}
	i := &Installation{root: filepath.Dir(bin), ID: parts[1], activeSHA256: parts[2]}
	root, err := privateInstallRoot(i.root)
	if err != nil {
		return nil, nil, err
	}
	aware, err := releaseLayout(root)
	root.Close()
	if err != nil || aware {
		return nil, nil, releaseUnavailable()
	}
	if err := checkPinnedBinary(exe, false, parts[2]); err != nil {
		return nil, nil, err
	}
	if err := i.checkReleaseRegistry(ctx); err != nil {
		return nil, nil, err
	}
	return i, func() {}, nil
}

func pinGenerationExecutable(ctx context.Context, exe, program string) (*Installation, func(), error) {
	generationDir := filepath.Dir(exe)
	releases := filepath.Dir(generationDir)
	bin := filepath.Dir(releases)
	rootPath := filepath.Dir(bin)
	generation := filepath.Base(generationDir)
	if !contracts.IsDigest(generation) || exe != releaseBinaryPath(rootPath, generation, program) {
		return nil, nil, releaseUnavailable()
	}
	canonical, err := filepath.EvalSymlinks(exe)
	if err != nil || canonical != exe {
		return nil, nil, releaseUnavailable()
	}
	root, err := openReleaseRoot(rootPath)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	lock, id, err := releaseGuard(ctx, root, false)
	if err != nil {
		return nil, nil, err
	}
	success := false
	defer func() {
		if !success {
			lock.Close()
		}
	}()
	active, err := currentRelease(root, id)
	if err != nil {
		return nil, nil, err
	}
	if generation != active.GenerationSHA256 {
		return nil, nil, contracts.Reject(contracts.CodeConflict, "executable belongs to a retired release generation")
	}
	i, err := lockedInstallation(root, lock, id)
	if err != nil {
		return nil, nil, err
	}
	i.ReleaseGenerationSHA256 = generation
	i.Factory, i.FactoryD = filepath.Join(bin, "factory"), filepath.Join(bin, "factoryd")
	if err := i.checkReleaseRegistry(ctx); err != nil {
		return nil, nil, err
	}
	success = true
	return i, func() { lock.Close() }, nil
}

func checkPinnedBinary(path string, daemon bool, expected string) error {
	snapshot, err := openPinnedBinary(path, expected)
	if err != nil {
		return err
	}
	defer snapshot.file.Close()
	if daemon {
		_, err = verifyDaemon(snapshot.file, snapshot.size)
		return err
	}
	return nil
}

func openPinnedBinary(path, expected string) (releaseSnapshot, error) {
	f, err := readPrivateFile(path, 0o500)
	if err != nil {
		return releaseSnapshot{}, unavailableOwnership()
	}
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(f, maxBinary+1))
	if err != nil || n == 0 || n > maxBinary || hex.EncodeToString(digest.Sum(nil)) != expected {
		f.Close()
		return releaseSnapshot{}, unavailableOwnership()
	}
	return releaseSnapshot{file: f, size: n, sha256: expected}, nil
}

func privateInstallRoot(path string) (*os.Root, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, contracts.Reject(contracts.CodeInvalid, "use a canonical private installation directory")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return nil, unavailableOwnership()
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || !ownedMode(info, 0o700) {
		return nil, unavailableOwnership()
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, unavailableOwnership()
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, unavailableOwnership()
	}
	return root, nil
}

func ownedMode(info os.FileInfo, mode os.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Getuid()) && info.Mode().Perm() == mode
}

func readPrivateFile(path string, mode os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, unavailableOwnership()
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !ownedMode(info, mode) {
		f.Close()
		return nil, unavailableOwnership()
	}
	return f, nil
}

func (i *Installation) withRegistry(ctx context.Context, use func(*os.Root, *os.File, ownershipRegistry) error) error {
	dir, err := privateInstallRoot(i.root)
	if err != nil {
		return err
	}
	defer dir.Close()
	if i.rootIdentity != nil {
		opened, err := dir.Stat(".")
		if err != nil || !os.SameFile(i.rootIdentity, opened) {
			return unavailableOwnership()
		}
	}
	lock, err := dir.OpenFile(registryLock, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return unavailableOwnership()
	}
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil || !info.Mode().IsRegular() || !ownedMode(info, 0o600) {
		return unavailableOwnership()
	}
	for {
		if ctx.Err() != nil {
			return unavailableOwnership()
		}
		if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
			break
		}
		if err != unix.EWOULDBLOCK && err != unix.EINTR {
			return unavailableOwnership()
		}
		select {
		case <-ctx.Done():
			return unavailableOwnership()
		case <-time.After(10 * time.Millisecond):
		}
	}
	observed, err := dir.Lstat(registryLock)
	if err != nil || !os.SameFile(info, observed) {
		return unavailableOwnership()
	}
	f, err := dir.OpenFile(registryName, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return unavailableOwnership()
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || !ownedMode(info, 0o600) {
		return unavailableOwnership()
	}
	var registry ownershipRegistry
	data, err := io.ReadAll(io.LimitReader(f, jsoninput.MaxBytes+1))
	if err != nil || jsoninput.Decode(data, &registry) != nil || registry.SchemaVersion != contracts.Version ||
		registry.InstallationID != i.ID || !registry.valid() {
		return unavailableOwnership()
	}
	pin, err := io.ReadAll(io.LimitReader(lock, sha256.Size*2+1))
	if err != nil || string(pin) != contracts.SHA256(data) {
		return unavailableOwnership()
	}
	if !i.rootStillSelected() {
		return unavailableOwnership()
	}
	return use(dir, lock, registry)
}

func (i *Installation) rootStillSelected() bool {
	if i.rootIdentity == nil {
		return true
	}
	current, err := os.Lstat(i.root)
	return err == nil && os.SameFile(i.rootIdentity, current)
}

func (r ownershipRegistry) valid() bool {
	if r.Owners == nil || len(r.Owners) > maxClaims {
		return false
	}
	scopes, paths := map[contracts.Scope]bool{}, map[string]bool{}
	for n, o := range r.Owners {
		if o.Target.APFS != "" && !contracts.IsDigest(o.Target.APFS) {
			return false
		}
		for _, prior := range r.Owners[:n] {
			if prior.Target.conflicts(o.Target) {
				return false
			}
		}
		if o.Scope.Validate() != nil || !filepath.IsAbs(o.Target.CommonDir) || filepath.Clean(o.Target.CommonDir) != o.Target.CommonDir ||
			o.Target.Inode == 0 || !contracts.IsDigest(o.EnrollmentDigest) || o.NamespaceID == "" || o.EpochID == "" ||
			scopes[o.Scope] || paths[o.Target.CommonDir] {
			return false
		}
		scopes[o.Scope], paths[o.Target.CommonDir] = true, true
	}
	return true
}

func unavailableOwnership() error {
	return contracts.Reject(contracts.CodeMissingLineage, "installed writable ownership state is unavailable; reconcile the original installation")
}

func (i *Installation) measureOwner(ctx context.Context, e contracts.Enrollment, namespaceID string) (repositoryOwner, error) {
	raw, err := gitWith(ctx, installedGit, e.RepositoryPath, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return repositoryOwner{}, contracts.Reject(contracts.CodeInvalid, "cannot measure Git common directory")
	}
	common, err := filepath.EvalSymlinks(raw)
	if err != nil || !filepath.IsAbs(common) || nested(i.root, common) || nested(common, i.root) ||
		nested(i.root, e.EvidenceRoot) || nested(e.EvidenceRoot, i.root) {
		return repositoryOwner{}, contracts.Reject(contracts.CodeInvalid, "installation, Git common directory and evidence roots must be separate")
	}
	f, err := os.OpenFile(common, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return repositoryOwner{}, contracts.Reject(contracts.CodeInvalid, "cannot open Git common directory")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.IsDir() {
		return repositoryOwner{}, contracts.Reject(contracts.CodeInvalid, "cannot inspect Git common directory")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Ino == 0 {
		return repositoryOwner{}, contracts.Reject(contracts.CodeInvalid, "cannot identify Git common directory")
	}
	digest, err := contracts.Digest(e)
	if err != nil {
		return repositoryOwner{}, err
	}
	stable, err := stableDirectory(f, stat)
	current, statErr := os.Lstat(common)
	if err != nil || statErr != nil || !os.SameFile(info, current) {
		return repositoryOwner{}, unavailableOwnership()
	}
	return repositoryOwner{repositoryIdentity{common, uint64(stat.Dev), uint64(stat.Ino), stable}, e.Scope, e.EpochID, digest, namespaceID}, nil
}

// An APFS directory may be mounted with a new device number. Treat the
// stored device as diagnostic only when both stable identities are present.
func (a repositoryIdentity) conflicts(b repositoryIdentity) bool {
	if a.APFS != "" && b.APFS != "" {
		return a.APFS == b.APFS
	}
	// A moved legacy directory could also have been remounted. Do not give
	// an ambiguous inode to another owner under a different path.
	return a.Inode == b.Inode && (a.Device == b.Device || a.APFS != b.APFS)
}

func (r ownershipRegistry) matchesOwner(want repositoryOwner) (bool, error) {
	for _, prior := range r.Owners {
		observed := want
		if prior.Target.APFS == "" {
			// Legacy claims still require their original device and inode.
			observed.Target.APFS = ""
		} else if observed.Target.APFS == prior.Target.APFS {
			observed.Target.Device = prior.Target.Device
		}
		if prior == observed {
			return true, nil
		}
		if prior.Scope == want.Scope || prior.Target.CommonDir == want.Target.CommonDir ||
			prior.Target.conflicts(want.Target) {
			return false, contracts.Reject(contracts.CodeConflict, "Git target or scope belongs to a different installed enrollment; reconcile the original owner")
		}
	}
	return false, nil
}

func (i *Installation) own(ctx context.Context, e contracts.Enrollment, namespaceID string, allowNew bool) (bool, error) {
	want, err := i.measureOwner(ctx, e, namespaceID)
	if err != nil {
		return false, err
	}
	var created bool
	err = i.withRegistry(ctx, func(root *os.Root, lock *os.File, r ownershipRegistry) error {
		if match, err := r.matchesOwner(want); match || err != nil {
			return err
		}
		if !allowNew {
			return unavailableOwnership()
		}
		if len(r.Owners) >= maxClaims {
			return contracts.Reject(contracts.CodeCapacity, "single-host installation supports at most 64 repository owners")
		}
		r.Owners = append(r.Owners, want)
		if err := saveRegistry(root, lock, r); err != nil {
			return unavailableOwnership()
		}
		created = true
		return nil
	})
	return created, err
}

func saveRegistry(root *os.Root, lock *os.File, state ownershipRegistry) error {
	data, err := json.Marshal(state)
	if err != nil || len(data) > jsoninput.MaxBytes {
		return unavailableOwnership()
	}
	return saveWitnessedFile(root, lock, registryName, ".ownership-", data)
}

func saveWitnessedFile(root *os.Root, witness *os.File, path, tempPrefix string, data []byte) error {
	name := tempPrefix + rand.Text()
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	_, err = f.Write(data)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := root.Rename(name, path); err != nil {
		return err
	}
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	if err := directory.Sync(); err != nil {
		return err
	}
	// Write the digest only after the replacement and its directory are
	// durable. An interruption between writes leaves mismatched evidence.
	_, err = witness.WriteAt([]byte(contracts.SHA256(data)), 0)
	return errors.Join(err, witness.Sync())
}
