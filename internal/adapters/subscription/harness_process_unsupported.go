//go:build !darwin && !linux

package subscription

import (
	"context"
	"errors"
	"os/exec"
)

type harnessGroup struct{}

func startHarness(*exec.Cmd) (*harnessGroup, error) {
	return nil, errors.New("subscription harness supervision is unsupported on this platform")
}

func (*harnessGroup) settle(context.Context, func() bool) bool { return false }

func (*harnessGroup) drain(context.Context) bool { return false }

func (*harnessGroup) release() bool { return false }

func (*harnessGroup) stop() bool { return false }
