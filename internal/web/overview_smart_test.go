package web

import (
	"context"
	"testing"
	"time"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/stats"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

func TestParseSMART(t *testing.T) {
	normal := `{"smart_status":{"passed":true},"temperature":{"current":0}}`
	tests := []struct {
		name, json, health, reason string
		exit                       int
		temperature                bool
	}{
		{name: "healthy at zero degrees", json: normal, health: "ok", temperature: true},
		{name: "health only", json: `{"smart_status":{"passed":true}}`, health: "ok"},
		{name: "temperature only", json: `{"temperature":{"current":0}}`, temperature: true, exit: 4},
		{name: "standby", json: normal, exit: 2},
		{name: "device access error", json: `{"smartctl":{"exit_status":2}}`, exit: 2},
		{name: "invalid output", json: `{`, exit: 8},
		{name: "failed assessment", json: `{"smart_status":{"passed":false}}`, health: "critical", reason: "smart_failed", exit: 8},
		{name: "current threshold", json: normal, health: "critical", reason: "threshold", exit: 16, temperature: true},
		{name: "past threshold", json: normal, health: "warning", reason: "past_threshold", exit: 32, temperature: true},
		{name: "pending sectors", json: `{"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":197,"name":"Current_Pending_Sector","raw":{"value":1}}]}}`, health: "warning", reason: "pending_sectors"},
		{name: "unrelated vendor attribute", json: `{"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":197,"name":"Vendor_Attribute","raw":{"value":1}}]}}`, health: "ok"},
		{name: "NVMe media errors", json: `{"smart_status":{"passed":true},"nvme_smart_health_information_log":{"media_errors":1}}`, health: "warning", reason: "media_errors"},
		{name: "NVMe critical warning", json: `{"nvme_smart_health_information_log":{"critical_warning":4,"media_errors":1}}`, health: "critical", reason: "smart_failed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := parseSMART([]byte(test.json), test.exit)
			if r.Health != test.health || r.Reason != test.reason || (r.Temperature != nil) != test.temperature {
				t.Fatalf("unexpected reading %+v", r)
			}
			if r.Temperature != nil && *r.Temperature != 0 {
				t.Fatalf("temperature = %d, want 0", *r.Temperature)
			}
		})
	}
}

func TestSMARTMonitorSharesReadingsAndExpiresInactiveDisks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var monitor smartMonitor
	device := timemachine.SMARTDevice{Path: "/dev/sda"}
	devices := map[string]timemachine.SMARTDevice{"/local1": device, "/local2": device}
	started := make(chan struct{}, 3)
	readings := make(chan smartReading)
	probe := func(ctx context.Context, _ timemachine.SMARTDevice, _ bool) smartReading {
		started <- struct{}{}
		select {
		case reading := <-readings:
			return reading
		case <-ctx.Done():
			return smartReading{}
		}
	}
	fill := func() []stats.Disk {
		disks := []stats.Disk{{Path: "/local1"}, {Path: "/local2"}, {Path: "/network"}}
		monitor.fill(ctx, disks, devices, probe)
		return disks
	}
	waitForProbe := func() {
		t.Helper()
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("SMART probe was not started")
		}
	}

	first := fill()
	waitForProbe()
	fill()
	select {
	case <-started:
		t.Fatal("concurrent polling duplicated a physical disk probe")
	default:
	}
	if first[0].SMARTHealth != "" {
		t.Fatal("first request should return before SMART data is ready")
	}
	temperature := 38
	readings <- smartReading{Temperature: &temperature, Health: "ok"}
	deadline := time.Now().Add(time.Second)
	var disks []stats.Disk
	for {
		disks = fill()
		if disks[0].SMARTHealth == "ok" || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if disks[0].TemperatureC != &temperature || disks[1].TemperatureC != &temperature || disks[2].TemperatureC != nil {
		t.Fatalf("unexpected readings for local partitions and a network share: %+v", disks)
	}

	monitor.mu.Lock()
	monitor.entries[device].checkedAt = time.Now().Add(-smartMaxAge)
	monitor.mu.Unlock()
	monitor.fill(ctx, nil, nil, probe)
	disks = fill()
	if disks[0].SMARTHealth != "" || disks[0].TemperatureC != nil {
		t.Fatal("an inactive disk inherited an expired reading")
	}
	waitForProbe()
}

func TestManualSMARTWaitsForBackgroundAndKeepsUnmountedResult(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var monitor smartMonitor
	device := timemachine.SMARTDevice{Path: "/dev/sda"}
	devices := map[string]timemachine.SMARTDevice{"/local": device}
	started := make(chan bool, 3)
	backgroundDone := make(chan struct{})
	probe := func(ctx context.Context, _ timemachine.SMARTDevice, wake bool) smartReading {
		started <- wake
		if wake {
			return smartReading{Health: "warning", Reason: "pending_sectors"}
		}
		select {
		case <-backgroundDone:
		case <-ctx.Done():
		}
		return smartReading{}
	}
	monitor.fill(ctx, []stats.Disk{{Path: "/local"}}, devices, probe)
	select {
	case wake := <-started:
		if wake {
			t.Fatal("background poll was allowed to wake the disk")
		}
	case <-ctx.Done():
		t.Fatal("background poll did not start")
	}
	result := make(chan smartReading, 1)
	go func() {
		reading, _ := monitor.check(ctx, device, probe)
		result <- reading
	}()
	select {
	case <-started:
		t.Fatal("manual check started while a background poll was running")
	case <-time.After(20 * time.Millisecond):
	}
	close(backgroundDone)
	select {
	case reading := <-result:
		if reading.Health != "warning" {
			t.Fatalf("manual check returned %+v", reading)
		}
	case <-ctx.Done():
		t.Fatal("manual check did not finish")
	}
	monitor.fill(ctx, nil, nil, probe)
	if reading := monitor.cached(device); reading.Health != "warning" {
		t.Fatalf("unmounted disk lost its manual reading: %+v", reading)
	}
	disks := []stats.Disk{{Path: "/local"}}
	monitor.fill(ctx, disks, devices, probe)
	if disks[0].SMARTHealth != "warning" {
		t.Fatalf("overview did not receive the manual reading: %+v", disks[0])
	}
}
