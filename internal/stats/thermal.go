package stats

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// readCPUTemperature prefers CPU thermal zones and falls back to a labeled SoC
// zone. When there are several sensors of the same kind, report the hottest.
func readCPUTemperature(root string) *int {
	zones, err := filepath.Glob(filepath.Join(root, "thermal_zone*"))
	if err != nil {
		return nil
	}
	var hottest *int
	cpuFound := false
	for _, zone := range zones {
		label, err := os.ReadFile(filepath.Join(zone, "type"))
		if err != nil {
			continue
		}
		parts := strings.FieldsFunc(strings.ToLower(string(label)), func(r rune) bool {
			return r == '-' || r == '_' || unicode.IsSpace(r)
		})
		isCPU := slices.Contains(parts, "cpu")
		if !isCPU && (cpuFound || !slices.Contains(parts, "soc")) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(zone, "temp"))
		if err != nil {
			continue
		}
		millidegrees, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || millidegrees < -273150 {
			continue
		}
		temperature := int(math.Round(float64(millidegrees) / 1000))
		if hottest == nil || isCPU && !cpuFound || temperature > *hottest {
			hottest = &temperature
		}
		cpuFound = cpuFound || isCPU
	}
	return hottest
}
