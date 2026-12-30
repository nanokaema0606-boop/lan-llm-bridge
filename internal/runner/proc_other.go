//go:build !windows

package runner

import "os/exec"

type jobHandle uintptr

func configureCmd(_ *exec.Cmd) {}

func attachKillOnClose(_ *exec.Cmd) jobHandle { return 0 }

func closeJob(_ jobHandle) {}
