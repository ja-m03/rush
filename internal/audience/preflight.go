package audience

import (
	"fmt"
	"runtime"

	"rush/internal/manifest"
)

// HeavyFrom is the crowd size that needs an explicit yes.
const HeavyFrom = 1000

// Preflight refuses a crowd this computer should not be surprised with.
func Preflight(m manifest.Manifest, heavy bool) error {
	free, err := freeMemory()
	if err != nil {
		return fmt.Errorf("free memory is unknown: %w", err)
	}
	return check(len(m.Buyers), heavy, runtime.NumCPU(), free)
}

func check(buyers int, heavy bool, cpus int, freeMiB uint64) error {
	if buyers >= HeavyFrom && !heavy {
		return fmt.Errorf("%d buyers can slow this computer down for minutes. Ask for it explicitly with -heavy, or use smoke", buyers)
	}
	// Measured use is far lower. The margin is for everything else that is open.
	needCPUs, needMiB := 2, uint64(512)
	if buyers >= HeavyFrom {
		needCPUs, needMiB = 4, 2048
	}
	if buyers >= 10*HeavyFrom {
		needCPUs, needMiB = 8, 4096
	}
	if cpus < needCPUs {
		return fmt.Errorf("%d buyers need %d logical CPUs, this computer has %d", buyers, needCPUs, cpus)
	}
	if freeMiB < needMiB {
		return fmt.Errorf("%d buyers need %d MiB of free memory, %d are free", buyers, needMiB, freeMiB)
	}
	return nil
}
