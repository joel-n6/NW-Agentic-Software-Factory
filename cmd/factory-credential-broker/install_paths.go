package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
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
	for _, directory := range []string{"state", "run"} {
		if err := brokervault.CheckFilesystemACL(filepath.Join(installRoot, directory), false); err != nil {
			return err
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
			if info.Mode() != os.ModeDir|0700 || !owned(info, uid) {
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
	return ok && info.Mode().IsRegular() && owned(info, uid) && native.Nlink == 1 &&
		info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0
}
