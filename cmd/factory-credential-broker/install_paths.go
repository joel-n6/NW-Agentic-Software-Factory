package main

import (
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokervault"
)

const launchAgentName = "org.nwagentic.software-factory.credential-broker.plist"

func checkProtectedBrokerPaths(installRoot string, uid int) error {
	// Check ancestors from the trust anchor outwards. A preceding directory
	// must be protected before its child path can be trusted.
	if err := protectedInstallDirectory(installRoot); err != nil {
		return err
	}
	for _, artifact := range []string{"factory-credential-broker", launchAgentName} {
		path := filepath.Join(installRoot, artifact)
		info, err := os.Lstat(path)
		if err != nil || !secureRegular(info, 0) || info.Mode().Perm()&0022 != 0 ||
			brokervault.CheckFilesystemACL(path, false) != nil {
			return errors.New("broker executable or LaunchAgent has unsafe ownership or access")
		}
	}
	if err := brokervault.CheckFilesystemACL(filepath.Join(installRoot, "state"), false); err != nil {
		return err
	}
	if err := protectedInstallDirectory(filepath.Join(installRoot, "run")); err != nil {
		return err
	}
	for _, name := range []string{socketName, controlName, readinessName} {
		if _, err := os.Lstat(filepath.Join(installRoot, "run", name)); !errors.Is(err, os.ErrNotExist) {
			return errors.New("legacy shared broker endpoint must be retired before serving")
		}
	}
	return checkPrivateBrokerEntries(filepath.Join(installRoot, "state"), uid, "")
}

func protectedInstallDirectory(path string) error {
	if parent := filepath.Dir(path); parent != path {
		if err := protectedInstallDirectory(parent); err != nil {
			return err
		}
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || !owned(info, 0) || info.Mode().Perm()&0022 != 0 ||
		brokervault.CheckFilesystemACL(path, true) != nil {
		return errors.New("broker installation ancestors must be protected by root")
	}
	return nil
}

func checkPrivateBrokerEntries(path string, uid int, privateSubdirectory string) error {
	directory, err := os.Open(path)
	if err != nil {
		return errors.New("broker private state is unavailable")
	}
	defer directory.Close()
	entries, err := directory.ReadDir(129)
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > 128 {
		return errors.New("broker private state contains unexpected entries")
	}
	for _, entry := range entries {
		info, err := entry.Info()
		// A concurrent write may have removed its temporary file.
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || brokervault.CheckFilesystemACL(filepath.Join(path, entry.Name()), false) != nil {
			return errors.New("broker private state contains an unsafe entry")
		}
		if entry.Name() == privateSubdirectory {
			if info.Mode() != os.ModeDir|0700 || !owned(info, uint64(uid)) {
				return errors.New("broker closure directory has unsafe ownership or access")
			}
			continue
		}
		if !secureRegular(info, uid) || info.Mode().Perm()&0077 != 0 {
			return errors.New("broker private state contains an unsafe entry")
		}
	}
	return nil
}

func secureRegular(info os.FileInfo, uid int) bool {
	native, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && owned(info, uint64(uid)) && native.Nlink == 1 &&
		info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0
}

func systemKeychainMode(installRoot string) (bool, error) {
	file, err := os.OpenFile(filepath.Join(installRoot, "keychain.mode"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	invalid := errors.New("administrator-installed Keychain mode is invalid or unsafe")
	if err != nil {
		return false, invalid
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !secureRegular(info, 0) || info.Mode().Perm() != 0444 ||
		!brokervault.CheckPrivateBrokerFileACL(file) {
		return false, invalid
	}
	const systemMode = "system\n"
	data, err := io.ReadAll(io.LimitReader(file, int64(len(systemMode)+1)))
	if err != nil || string(data) != systemMode {
		return false, invalid
	}
	return true, nil
}

// Both independently protected directories must still be empty. A partially
// initialized or damaged budget must fail startup for operator recovery.
func emptyPolicyDirectories(state, guard string) bool {
	for _, path := range []string{state, guard} {
		dir, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
		if err != nil {
			return false
		}
		names, err := dir.Readdirnames(1)
		_ = dir.Close()
		if !errors.Is(err, io.EOF) || len(names) != 0 {
			return false
		}
	}
	return true
}

// The installer publishes this single root-owned enrollment beside the binary.
func enrolledController(installRoot string, brokerUID int) (uint32, error) {
	invalid := errors.New("the administrator-installed controller UID is missing or unsafe")
	path := filepath.Join(installRoot, "controller.uid")
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return 0, invalid
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !secureRegular(info, 0) || info.Mode().Perm() != 0444 ||
		!brokervault.CheckPrivateBrokerFileACL(file) {
		return 0, invalid
	}
	data, err := io.ReadAll(io.LimitReader(file, 12))
	if err != nil {
		return 0, invalid
	}
	raw := strings.TrimSuffix(string(data), "\n")
	uid, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || uid == 0 || uid == uint64(brokerUID) || string(data) != strconv.FormatUint(uid, 10)+"\n" {
		return 0, invalid
	}
	return uint32(uid), nil
}

func isolateControllerDirectory(path string, uid uint32) error {
	dir, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	return brokervault.GrantBrokerSocketTraversal(dir, uid)
}
