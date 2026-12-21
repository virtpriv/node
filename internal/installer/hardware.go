// internal/installer/hardware.go

package installer

// The installer measures the machine it runs on, reading memory from
// /proc/meminfo. Preflight refuses a machine below the limit set here.
// Storage requirements are enforced by optional add-ons that need them.

import (
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/virtpriv/node/internal/bytesize"
)

// Hardware is the measured machine, in bytes. A zero field was not measured.
type Hardware struct {
	MemoryBytes uint64 // MemTotal
}

// The smallest machine the installer accepts. The README asks for 4 GB of
// memory. The limit is lower so that a machine sold at that size passes
// whether the provider counts in GB or GiB.
const (
	minMemoryBytes = 3_400 * bytesize.MB
)

// DetectHardware measures the machine. A measurement that fails leaves its
// field zero, which the checks treat as unknown.
func DetectHardware() Hardware {
	var hw Hardware

	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		hw.MemoryBytes = parseMemTotal(string(data))
	}

	return hw
}

// parseMemTotal extracts MemTotal from /proc/meminfo content, in bytes.
// /proc/meminfo counts in units of 1024 bytes. It returns 0 when the line is
// absent or garbled.
func parseMemTotal(meminfo string) uint64 {
	for _, line := range strings.Split(meminfo, "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil || kb > math.MaxUint64/1024 {
			return 0
		}
		return kb * 1024
	}
	return 0
}
