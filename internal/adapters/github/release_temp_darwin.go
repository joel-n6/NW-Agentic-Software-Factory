package github

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func secureVerificationStaging(dir string) error {
	// A root-owned sticky /tmp can still carry a default ACL. Clear it before
	// placing the reviewed verifier or candidate bytes in the new directory.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/chmod", "-N", dir)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	if err := cmd.Run(); err != nil {
		return errors.Join(ctx.Err(), err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Geteuid()) || !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("verification staging owner or mode changed")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("verification staging was populated before ACL removal")
	}
	return nil
}
