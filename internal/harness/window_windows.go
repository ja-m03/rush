package harness

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// unseen starts a program without a window. The harness has no console, so
// Windows would give its worker one of its own: a terminal that jumps up on the
// screen of whoever pressed the button. Closing it, by hand or because the
// terminal itself ends, would also end the worker in the middle of its work.
func unseen(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
