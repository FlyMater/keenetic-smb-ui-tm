package stats

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadCPUTemperature(t *testing.T) {
	root := t.TempDir()
	addZone := func(name, label, temp string) {
		t.Helper()
		zone := filepath.Join(root, "thermal_zone"+name)
		if err := os.Mkdir(zone, 0700); err != nil {
			t.Fatal(err)
		}
		for key, value := range map[string]string{"type": label, "temp": temp} {
			if err := os.WriteFile(filepath.Join(zone, key), []byte(value), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}

	addZone("0", "wifi-thermal", "91000")
	addZone("1", "cpu-thermal", "invalid")
	if got := readCPUTemperature(root); got != nil {
		t.Fatalf("temperature = %d without a readable CPU or SoC zone", *got)
	}

	addZone("2", "soc_thermal\n", "78330")
	if got := readCPUTemperature(root); got == nil || *got != 78 {
		t.Fatalf("expected SoC fallback of 78 °C, got %v", got)
	}

	addZone("3", "cpu-thermal\n", "0")
	if got := readCPUTemperature(root); got == nil || *got != 0 {
		t.Fatalf("expected valid CPU temperature of 0 °C, got %v", got)
	}

	addZone("4", "CPU-package\n", "68958\n")
	if got := readCPUTemperature(root); got == nil || *got != 69 {
		t.Fatalf("expected hottest CPU reading of 69 °C, got %v", got)
	}
}
