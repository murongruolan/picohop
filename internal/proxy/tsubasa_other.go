//go:build !windows

package proxy

import "os/exec"

func startYamabiko(cmd *exec.Cmd) (func(), error) { return func() {}, cmd.Start() }
