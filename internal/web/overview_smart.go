package web

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/stats"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

const (
	smartInterval = time.Minute
	smartMaxAge   = smartInterval + 15*time.Second
	smartTimeout  = 3 * time.Second
)

type smartReading struct {
	Temperature *int   `json:"temperature_c,omitempty"`
	Health      string `json:"smart_health,omitempty"`
	Reason      string `json:"smart_reason,omitempty"`
}

type smartEntry struct {
	reading   smartReading
	checkedAt time.Time
	inFlight  chan struct{}
}

type smartProbe func(context.Context, timemachine.SMARTDevice, bool) smartReading

type smartMonitor struct {
	mu      sync.Mutex
	entries map[timemachine.SMARTDevice]*smartEntry
	active  map[timemachine.SMARTDevice]bool
	running bool
}

func (m *smartMonitor) entry(device timemachine.SMARTDevice) *smartEntry {
	if m.entries == nil {
		m.entries = make(map[timemachine.SMARTDevice]*smartEntry)
	}
	entry := m.entries[device]
	if entry == nil {
		entry = &smartEntry{}
		m.entries[device] = entry
	}
	return entry
}

func (m *smartMonitor) cached(device timemachine.SMARTDevice) smartReading {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry := m.entries[device]; entry != nil && time.Since(entry.checkedAt) < smartMaxAge {
		return entry.reading
	}
	return smartReading{}
}

func (m *smartMonitor) fill(ctx context.Context, disks []stats.Disk, devices map[string]timemachine.SMARTDevice, probe smartProbe) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	active := make(map[timemachine.SMARTDevice]bool, len(devices))
	due := false
	for i := range disks {
		device, ok := devices[disks[i].Path]
		if !ok {
			continue
		}
		active[device] = true
		entry := m.entry(device)
		age := now.Sub(entry.checkedAt)
		due = due || entry.inFlight == nil && age >= smartInterval
		if age < smartMaxAge {
			disks[i].TemperatureC = entry.reading.Temperature
			disks[i].SMARTHealth = entry.reading.Health
			disks[i].SMARTReason = entry.reading.Reason
		}
	}
	for device, entry := range m.entries {
		if !active[device] && entry.inFlight == nil && now.Sub(entry.checkedAt) >= smartMaxAge {
			delete(m.entries, device)
		}
	}
	m.active = active
	if due && !m.running && ctx.Err() == nil {
		m.running = true
		go m.run(ctx, probe)
	}
}

func (m *smartMonitor) run(ctx context.Context, probe smartProbe) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer func() { m.running = false }()
	for ctx.Err() == nil {
		var device timemachine.SMARTDevice
		var entry *smartEntry
		now := time.Now()
		for candidate := range m.active {
			cached := m.entries[candidate]
			if cached.inFlight == nil && now.Sub(cached.checkedAt) >= smartInterval {
				device, entry = candidate, cached
				break
			}
		}
		if entry == nil {
			return
		}
		entry.inFlight = make(chan struct{})
		m.mu.Unlock()
		m.poll(ctx, device, entry, false, probe)
		m.mu.Lock()
	}
}

func (m *smartMonitor) check(ctx context.Context, device timemachine.SMARTDevice, probe smartProbe) (smartReading, error) {
	for ctx.Err() == nil {
		m.mu.Lock()
		entry := m.entry(device)
		inFlight := entry.inFlight
		if inFlight == nil {
			entry.inFlight = make(chan struct{})
			m.mu.Unlock()
			return m.poll(ctx, device, entry, true, probe), ctx.Err()
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-inFlight:
		}
	}
	return smartReading{}, ctx.Err()
}

func (m *smartMonitor) poll(ctx context.Context, device timemachine.SMARTDevice, entry *smartEntry, wake bool, probe smartProbe) smartReading {
	query, cancel := context.WithTimeout(ctx, smartTimeout)
	defer cancel()
	reading := probe(query, device, wake)
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() == nil {
		entry.reading = reading
		entry.checkedAt = time.Now()
	}
	close(entry.inFlight)
	entry.inFlight = nil
	return reading
}

func smartctlPath() string {
	for _, path := range []string{"/opt/sbin/smartctl", "/opt/bin/smartctl"} {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path
		}
	}
	path, _ := exec.LookPath("smartctl")
	return path
}

func readSMART(ctx context.Context, device timemachine.SMARTDevice, wake bool) smartReading {
	path := smartctlPath()
	if path == "" || !device.Present() {
		return smartReading{}
	}
	args := []string{"-j"}
	if !wake {
		args = append(args, "-n", "standby")
	}
	cmd := exec.CommandContext(ctx, path, append(args, "-H", "-A", device.Path)...)
	cmd.WaitDelay = 250 * time.Millisecond
	raw, err := cmd.Output()
	if ctx.Err() != nil || !device.Present() {
		return smartReading{}
	}
	exitStatus := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() < 0 {
			return smartReading{}
		}
		exitStatus = exit.ExitCode()
	}
	return parseSMART(raw, exitStatus)
}

func parseSMART(raw []byte, exitStatus int) smartReading {
	// Bits 0 and 1 include command-line, open and standby errors. Higher
	// bits can accompany valid JSON, including a failing health assessment.
	if exitStatus&0x03 != 0 {
		return smartReading{}
	}
	var report struct {
		Temperature struct {
			Current *int `json:"current"`
		} `json:"temperature"`
		Status struct {
			Passed *bool `json:"passed"`
		} `json:"smart_status"`
		ATA struct {
			Table []struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
				Raw  struct {
					Value uint64 `json:"value"`
				} `json:"raw"`
			} `json:"table"`
		} `json:"ata_smart_attributes"`
		NVMe struct {
			CriticalWarning uint64 `json:"critical_warning"`
			MediaErrors     uint64 `json:"media_errors"`
		} `json:"nvme_smart_health_information_log"`
	}
	if json.Unmarshal(raw, &report) != nil {
		return smartReading{}
	}
	reading := smartReading{Temperature: report.Temperature.Current}
	switch {
	case report.Status.Passed != nil && !*report.Status.Passed, exitStatus&0x08 != 0, report.NVMe.CriticalWarning != 0:
		reading.Health, reading.Reason = "critical", "smart_failed"
	case exitStatus&0x10 != 0:
		reading.Health, reading.Reason = "critical", "threshold"
	case exitStatus&0x20 != 0:
		reading.Health, reading.Reason = "warning", "past_threshold"
	case report.NVMe.MediaErrors > 0:
		reading.Health, reading.Reason = "warning", "media_errors"
	default:
		for _, attribute := range report.ATA.Table {
			if attribute.Raw.Value == 0 {
				continue
			}
			name := strings.ToLower(attribute.Name)
			switch {
			case attribute.ID == 5 && (name == "reallocated_sector_ct" || name == "reallocated_sector_count"):
				reading.Health, reading.Reason = "warning", "reallocated_sectors"
			case attribute.ID == 197 && name == "current_pending_sector":
				reading.Health, reading.Reason = "warning", "pending_sectors"
			case attribute.ID == 198 && name == "offline_uncorrectable":
				reading.Health, reading.Reason = "warning", "uncorrectable_sectors"
			}
			if reading.Health != "" {
				return reading
			}
		}
		if report.Status.Passed != nil {
			reading.Health = "ok"
		}
	}
	return reading
}
