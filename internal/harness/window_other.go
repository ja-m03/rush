//go:build !windows

package harness

import "os/exec"

// unseen has nothing to do where programs do not come with a window.
func unseen(*exec.Cmd) {}
