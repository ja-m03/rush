package harness

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

// A worker with a window ends when somebody closes it, and until then it is in
// the way. detached is how the harness itself runs: without a console that its
// worker could share.
func TestWorkerHasNoWindow(t *testing.T) {
	const detached = 0x00000008
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "HARNESS_TEST_CHILD=harness")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detached}
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "window 0" {
		t.Fatalf("the worker of a harness without a console has a window: %q %v", out, err)
	}
}

func init() {
	switch os.Getenv("HARNESS_TEST_CHILD") {
	case "harness":
		worker := Spare(os.Args[0], append(os.Environ(), "HARNESS_TEST_CHILD=worker"))
		worker.Stdout, worker.Stderr = os.Stdout, os.Stderr
		if err := worker.Run(); err != nil {
			println(err.Error())
			os.Exit(1)
		}
		os.Exit(0)
	case "worker":
		window, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
		if window != 0 {
			window = 1
		}
		os.Stdout.WriteString("window " + string(rune('0'+window)))
		os.Exit(0)
	}
}
