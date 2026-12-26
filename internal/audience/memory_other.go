//go:build !windows

package audience

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// freeMemory is what programs can still get without swapping, in MiB. Only
// Linux says so in a file. Elsewhere the person at the keyboard has to judge.
func freeMemory() (uint64, error) {
	if runtime.GOOS != "linux" {
		return 1 << 20, nil
	}
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(raw)) {
		var kib uint64
		if n, _ := fmt.Sscanf(line, "MemAvailable: %d kB", &kib); n == 1 {
			return kib >> 10, nil
		}
	}
	return 0, fmt.Errorf("/proc/meminfo has no MemAvailable")
}
