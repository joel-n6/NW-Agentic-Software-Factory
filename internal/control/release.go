package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

const (
	releaseProtocol = "nw-agentic-software-factory/installation-generation/v2"
	releaseMarker   = "release-generation"
	releaseDir      = "bin/releases"
	releaseCurrent  = "bin/current"
	releaseManifest = "release.json"
)

// ReleaseGeneration identifies one selection of an immutable executable pair.
type ReleaseGeneration struct {
	GenerationSHA256      string `json:"generation_sha256"`
	InstallationID        string `json:"installation_id"`
	FactorySHA256         string `json:"factory_sha256"`
	FactoryDSHA256        string `json:"factoryd_sha256"`
	Revision              string `json:"revision,omitempty"`
	PriorGenerationSHA256 string `json:"prior_generation_sha256,omitempty"`
}

// ReleaseSwitch compares the current generation before selecting a pinned
// external pair or a retained ancestor from this installation.
type ReleaseSwitch struct {
	ExpectedGenerationSHA256 string
	FactoryPath              string
	FactoryDPath             string
	FactorySHA256            string
	FactoryDSHA256           string
	RollbackGenerationSHA256 string
}

type releaseRecord struct {
	Protocol              string `json:"protocol"`
	Nonce                 string `json:"nonce"`
	InstallationID        string `json:"installation_id"`
	FactorySHA256         string `json:"factory_sha256"`
	FactoryDSHA256        string `json:"factoryd_sha256"`
	Revision              string `json:"revision,omitempty"`
	PriorGenerationSHA256 string `json:"prior_generation_sha256,omitempty"`
}

func (r releaseRecord) view(digest string) ReleaseGeneration {
	return ReleaseGeneration{GenerationSHA256: digest, InstallationID: r.InstallationID, FactorySHA256: r.FactorySHA256,
		FactoryDSHA256: r.FactoryDSHA256, Revision: r.Revision, PriorGenerationSHA256: r.PriorGenerationSHA256}
}

func (i *Installation) Root() string {
	if i == nil {
		return ""
	}
	return i.root
}

func (i *Installation) GenerationSHA256() string {
	if i == nil {
		return ""
	}
	return i.ReleaseGenerationSHA256
}

func releaseUnavailable() error {
	return contracts.Reject(contracts.CodeUnknown, "installation release state cannot be verified")
}

// The launcher pins an immutable executable pathname before exec. Darwin
// records the caller's executable path, which can otherwise be a mutable alias.
func releaseLauncher(program string) []byte {
	return []byte("#!/bin/sh\n" + `set -eu
case "$0" in
  /*) invoked=$0 ;;
  *) invoked=./$0 ;;
esac
launcher=$(PATH=/usr/bin:/bin realpath "$invoked")
bin=${launcher%/*}
current=$(/usr/bin/readlink "$bin/current")
case "$current" in
  releases/*) generation=${current#releases/} ;;
  *) exit 1 ;;
esac
case "$generation" in
  ''|*[!0123456789abcdef]*) exit 1 ;;
esac
[ "${#generation}" -eq 64 ]
exec "$bin/releases/$generation/` + program + `-v2" "$@"
`)
}

func verifyReleaseLaunchers(root *os.Root) error {
	for _, program := range []string{"factory", "factoryd"} {
		data, err := readReleaseFile(root, "bin/"+program, 0o500, 4096)
		if err != nil || !bytes.Equal(data, releaseLauncher(program)) {
			return releaseUnavailable()
		}
	}
	return nil
}

func readReleaseFile(root *os.Root, path string, mode os.FileMode, limit int64) ([]byte, error) {
	f, err := root.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, releaseUnavailable()
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !ownedMode(info, mode) || info.Size() <= 0 || info.Size() > limit {
		return nil, releaseUnavailable()
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, releaseUnavailable()
	}
	return data, nil
}

func createReleaseFile(root *os.Root, path string, mode os.FileMode, data []byte) error {
	f, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	return errors.Join(writeErr, f.Sync(), f.Close())
}

func releaseGuard(ctx context.Context, root *os.Root, exclusive bool) (*os.File, string, error) {
	// The private installation directory stays in place across cutover. A
	// cold restore may replace it after all old services have stopped.
	lock, err := root.Open(".")
	if err != nil {
		return nil, "", releaseUnavailable()
	}
	good := false
	defer func() {
		if !good {
			lock.Close()
		}
	}()
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if err := unix.Flock(int(lock.Fd()), mode|unix.LOCK_NB); err != nil {
		if err == unix.EWOULDBLOCK {
			return nil, "", contracts.Reject(contracts.CodeConflict, "release generation is busy; stop installed pollers and finish operator commands")
		}
		return nil, "", releaseUnavailable()
	}
	info, err := lock.Stat()
	current, pathErr := os.Lstat(root.Name())
	if err != nil || pathErr != nil || !info.IsDir() || !ownedMode(info, 0o700) || !os.SameFile(info, current) {
		return nil, "", releaseUnavailable()
	}
	data, err := readReleaseFile(root, releaseMarker, 0o400, 64)
	if err != nil || !contracts.IsDigest(string(data)) {
		return nil, "", releaseUnavailable()
	}
	good = true
	return lock, string(data), nil
}

func lockedInstallation(root *os.Root, lock *os.File, id string) (*Installation, error) {
	identity, err := lock.Stat()
	if err != nil {
		return nil, releaseUnavailable()
	}
	i := &Installation{root: root.Name(), ID: id, rootIdentity: identity}
	if !i.rootStillSelected() {
		return nil, releaseUnavailable()
	}
	return i, nil
}

func readReleaseRecord(root *os.Root, id, generation string) (releaseRecord, error) {
	var record releaseRecord
	if !contracts.IsDigest(id) || !contracts.IsDigest(generation) {
		return record, releaseUnavailable()
	}
	path := releaseDir + "/" + generation
	for _, subdir := range []string{"bin", releaseDir, path} {
		info, err := root.Lstat(subdir)
		if err != nil || !info.IsDir() || !ownedMode(info, 0o700) {
			return record, releaseUnavailable()
		}
	}
	data, err := readReleaseFile(root, path+"/"+releaseManifest, 0o400, jsoninput.MaxBytes)
	if err != nil || jsoninput.Decode(data, &record) != nil || contracts.SHA256(data) != generation ||
		record.Protocol != releaseProtocol || record.InstallationID != id || !contracts.IsDigest(record.Nonce) ||
		!contracts.IsDigest(record.FactorySHA256) || !contracts.IsDigest(record.FactoryDSHA256) ||
		(record.PriorGenerationSHA256 != "" && !contracts.IsDigest(record.PriorGenerationSHA256)) {
		return releaseRecord{}, releaseUnavailable()
	}
	return record, nil
}

func currentRelease(root *os.Root, id string) (ReleaseGeneration, error) {
	target, err := root.Readlink(releaseCurrent)
	generation, ok := strings.CutPrefix(target, "releases/")
	if err != nil || !ok || !contracts.IsDigest(generation) {
		return ReleaseGeneration{}, releaseUnavailable()
	}
	record, err := readReleaseRecord(root, id, generation)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	if err := verifyReleaseLaunchers(root); err != nil {
		return ReleaseGeneration{}, err
	}
	if err := verifyReleaseRecordPair(root.Name(), generation, record); err != nil {
		return ReleaseGeneration{}, err
	}
	return record.view(generation), nil
}

func verifyReleaseRecordPair(root, generation string, record releaseRecord) error {
	var pair releasePair
	var err error
	pair.cli, err = openPinnedBinary(releaseBinaryPath(root, generation, "factory"), record.FactorySHA256)
	if err != nil {
		return releaseUnavailable()
	}
	defer func() { pair.close() }()
	pair.daemon, err = openPinnedBinary(releaseBinaryPath(root, generation, "factoryd"), record.FactoryDSHA256)
	if err != nil {
		return releaseUnavailable()
	}
	revision, err := verifyReleasePair(pair)
	if err != nil || revision != record.Revision {
		return releaseUnavailable()
	}
	return nil
}

func releaseBinaryPath(root, generation, program string) string {
	return filepath.Join(root, releaseDir, generation, program+"-v2")
}

func releaseLayout(root *os.Root) (bool, error) {
	if _, err := root.Lstat(releaseMarker); err == nil {
		return true, nil
	} else if !os.IsNotExist(err) {
		return false, releaseUnavailable()
	}
	for _, name := range []string{releaseDir, releaseCurrent} {
		if _, err := root.Lstat(name); !os.IsNotExist(err) {
			return false, releaseUnavailable()
		}
	}
	var id string
	for _, program := range []string{"factory", "factoryd"} {
		link, err := root.Readlink("bin/" + program)
		parts := strings.Split(link, "-")
		if err != nil || len(parts) != 3 || parts[0] != program ||
			!contracts.IsDigest(parts[1]) || !contracts.IsDigest(parts[2]) || (id != "" && id != parts[1]) {
			return false, releaseUnavailable()
		}
		id = parts[1]
	}
	return false, nil
}

func installReleaseGeneration(root *os.Root, id, previous string, pair releasePair) (ReleaseGeneration, error) {
	record := releaseRecord{Protocol: releaseProtocol, Nonce: contracts.SHA256([]byte(rand.Text())),
		InstallationID: id, FactorySHA256: pair.cli.sha256, FactoryDSHA256: pair.daemon.sha256,
		Revision: pair.revision, PriorGenerationSHA256: previous}
	data, err := json.Marshal(record)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	digest := contracts.SHA256(data)
	stage := releaseDir + "/.stage-" + rand.Text()
	if err := root.Mkdir(stage, 0o700); err != nil {
		return ReleaseGeneration{}, err
	}
	defer root.RemoveAll(stage)
	for program, snapshot := range map[string]releaseSnapshot{"factory": pair.cli, "factoryd": pair.daemon} {
		if err := publishReleaseBinary(root, stage+"/"+program+"-v2", snapshot); err != nil {
			return ReleaseGeneration{}, err
		}
	}
	if err := createReleaseFile(root, stage+"/"+releaseManifest, 0o400, data); err != nil {
		return ReleaseGeneration{}, err
	}
	if err := syncReleaseDirectory(root, stage); err != nil {
		return ReleaseGeneration{}, err
	}
	if err := root.Rename(stage, releaseDir+"/"+digest); err != nil {
		return ReleaseGeneration{}, err
	}
	if err := syncReleaseDirectory(root, releaseDir); err != nil {
		return ReleaseGeneration{}, err
	}
	return record.view(digest), nil
}

func publishReleaseSelection(root *os.Root, generation ReleaseGeneration) error {
	temp := "bin/.current-" + rand.Text()
	if err := root.Symlink("releases/"+generation.GenerationSHA256, temp); err != nil {
		return err
	}
	defer root.Remove(temp)
	if err := root.Rename(temp, releaseCurrent); err != nil {
		return err
	}
	return syncReleaseSelection(root)
}

func syncReleaseDirectory(root *os.Root, path string) error {
	directory, err := root.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || !info.IsDir() || !ownedMode(info, 0o700) {
		return releaseUnavailable()
	}
	return directory.Sync()
}

func syncReleaseSelection(root *os.Root) error {
	if err := syncReleaseDirectory(root, "bin"); err != nil {
		return contracts.WithCause(contracts.CodeUnknown, "release pointer is visible but its directory flush is unconfirmed; retry release status before restarting workers", err)
	}
	return nil
}

func initializeRelease(root *os.Root, id string, pair releasePair) (ReleaseGeneration, error) {
	if err := createReleaseFile(root, releaseMarker, 0o400, []byte(id)); err != nil {
		return ReleaseGeneration{}, err
	}
	if err := root.Mkdir("bin", 0o700); err != nil {
		return ReleaseGeneration{}, err
	}
	if err := root.Mkdir(releaseDir, 0o700); err != nil {
		return ReleaseGeneration{}, err
	}
	for _, name := range []string{"factory", "factoryd"} {
		if err := createReleaseFile(root, "bin/"+name, 0o500, releaseLauncher(name)); err != nil {
			return ReleaseGeneration{}, err
		}
	}
	generation, err := installReleaseGeneration(root, id, "", pair)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	if err := syncReleaseDirectory(root, "."); err != nil {
		return ReleaseGeneration{}, err
	}
	return generation, publishReleaseSelection(root, generation)
}

func openReleaseRoot(rootPath string) (*os.Root, error) {
	root, err := privateInstallRoot(rootPath)
	if err != nil {
		return nil, err
	}
	v2, err := releaseLayout(root)
	if !v2 || err != nil {
		root.Close()
		if err != nil {
			return nil, err
		}
		return nil, contracts.Reject(contracts.CodeInvalid, "legacy installation has no release generation; migration is unsupported")
	}
	return root, nil
}

func ReadRelease(ctx context.Context, rootPath string) (ReleaseGeneration, error) {
	root, err := openReleaseRoot(rootPath)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	defer root.Close()
	lock, id, err := releaseGuard(ctx, root, false)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	defer lock.Close()
	i, err := lockedInstallation(root, lock, id)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	if err := i.checkReleaseRegistry(ctx); err != nil {
		return ReleaseGeneration{}, err
	}
	current, err := currentRelease(root, id)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	// A prior activation may have selected the pointer and then lost its
	// directory flush. Reconcile that durability boundary before readback.
	if err := syncReleaseSelection(root); err != nil {
		return ReleaseGeneration{}, err
	}
	if !i.rootStillSelected() {
		return ReleaseGeneration{}, releaseUnavailable()
	}
	return current, nil
}

func (i *Installation) checkReleaseRegistry(ctx context.Context) error {
	return i.withRegistry(ctx, func(*os.Root, *os.File, ownershipRegistry) error { return nil })
}

func (s ReleaseSwitch) validate() error {
	if !contracts.IsDigest(s.ExpectedGenerationSHA256) {
		return contracts.Reject(contracts.CodeInvalid, "release switch requires the exact current generation digest")
	}
	if s.RollbackGenerationSHA256 != "" {
		if !contracts.IsDigest(s.RollbackGenerationSHA256) || s.FactoryPath != "" || s.FactoryDPath != "" ||
			s.FactorySHA256 != "" || s.FactoryDSHA256 != "" || s.RollbackGenerationSHA256 == s.ExpectedGenerationSHA256 {
			return contracts.Reject(contracts.CodeInvalid, "rollback requires one distinct retained generation")
		}
		return nil
	}
	if !filepath.IsAbs(s.FactoryPath) || !filepath.IsAbs(s.FactoryDPath) ||
		!contracts.IsDigest(s.FactorySHA256) || !contracts.IsDigest(s.FactoryDSHA256) {
		return contracts.Reject(contracts.CodeInvalid, "activation requires two absolute executable paths and exact SHA-256 pins")
	}
	return nil
}

func SwitchRelease(ctx context.Context, rootPath string, spec ReleaseSwitch) (ReleaseGeneration, error) {
	if err := spec.validate(); err != nil {
		return ReleaseGeneration{}, err
	}
	root, err := openReleaseRoot(rootPath)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	defer root.Close()
	lock, id, err := releaseGuard(ctx, root, true)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	defer lock.Close()
	i, err := lockedInstallation(root, lock, id)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	if err := i.checkReleaseRegistry(ctx); err != nil {
		return ReleaseGeneration{}, err
	}
	current, err := currentRelease(root, id)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	if current.GenerationSHA256 != spec.ExpectedGenerationSHA256 {
		return ReleaseGeneration{}, contracts.Reject(contracts.CodeConflict, "current release differs from the expected generation")
	}
	if spec.RollbackGenerationSHA256 != "" {
		retained, err := retainedRelease(ctx, root, current, spec.RollbackGenerationSHA256)
		if err != nil {
			return ReleaseGeneration{}, err
		}
		spec.FactoryPath = releaseBinaryPath(rootPath, retained.GenerationSHA256, "factory")
		spec.FactoryDPath = releaseBinaryPath(rootPath, retained.GenerationSHA256, "factoryd")
		spec.FactorySHA256, spec.FactoryDSHA256 = retained.FactorySHA256, retained.FactoryDSHA256
	}
	stageName := releaseDir + "/.input-" + rand.Text()
	if err := root.Mkdir(stageName, 0o700); err != nil {
		return ReleaseGeneration{}, err
	}
	defer root.RemoveAll(stageName)
	stage, err := root.OpenRoot(stageName)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	defer stage.Close()
	pair, err := stageInstallPair(spec.FactoryPath, spec.FactoryDPath, stage)
	defer pair.close()
	if err != nil {
		return ReleaseGeneration{}, err
	}
	if pair.cli.sha256 != spec.FactorySHA256 || pair.daemon.sha256 != spec.FactoryDSHA256 {
		return ReleaseGeneration{}, contracts.Reject(contracts.CodeConflict, "release executables differ from their expected SHA-256 pins")
	}
	next, err := installReleaseGeneration(root, id, current.GenerationSHA256, pair)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	if err := ctx.Err(); err != nil {
		return ReleaseGeneration{}, err
	}
	if !i.rootStillSelected() {
		return ReleaseGeneration{}, releaseUnavailable()
	}
	return next, publishReleaseSelection(root, next)
}

func retainedRelease(ctx context.Context, root *os.Root, current ReleaseGeneration, wanted string) (ReleaseGeneration, error) {
	for prior := current.PriorGenerationSHA256; prior != ""; {
		if err := ctx.Err(); err != nil {
			return ReleaseGeneration{}, err
		}
		record, err := readReleaseRecord(root, current.InstallationID, prior)
		if err != nil {
			return ReleaseGeneration{}, err
		}
		if prior == wanted {
			return record.view(prior), nil
		}
		prior = record.PriorGenerationSHA256
	}
	return ReleaseGeneration{}, contracts.Reject(contracts.CodeConflict, "rollback target is absent from the retained release history")
}
