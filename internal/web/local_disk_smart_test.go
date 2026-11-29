package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

func TestLocalDiskSMARTChecksUnpartitionedDiskInReadOnlyMode(t *testing.T) {
	cfg := config.Default()
	cfg.Web.ReadOnly = true
	server := &Server{cfg: cfg, sessions: newSessions()}
	device := timemachine.SMARTDevice{Path: "/dev/sda"}
	probes := 0
	connected := true
	disconnectDuringRead := false
	temperature := 36
	handler := server.localDiskSMART(func(name, token string) timemachine.SMARTDevice {
		if connected && name == "sda" && token == "identity" {
			return device
		}
		return timemachine.SMARTDevice{}
	}, func(_ context.Context, got timemachine.SMARTDevice, wake bool) smartReading {
		probes++
		if got != device || !wake {
			t.Fatalf("manual SMART probe got device %+v, wake %t", got, wake)
		}
		if disconnectDuringRead {
			connected = false
		}
		return smartReading{Temperature: &temperature, Health: "ok"}
	})
	request := func(method, token string, authenticate bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/local-disks/smart?disk=sda&id="+token, nil)
		if authenticate {
			r.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
		}
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, r)
		return result
	}
	if r := request(http.MethodGet, "identity", false); r.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized check returned %d", r.Code)
	}
	if r := request(http.MethodPost, "identity", true); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST returned %d", r.Code)
	}
	server.operations.Lock()
	r := request(http.MethodGet, "identity", true)
	server.operations.Unlock()
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "Storage operation in progress") {
		t.Fatalf("busy storage check returned %d: %s", r.Code, r.Body)
	}
	if r := request(http.MethodGet, "old-token", true); r.Code != http.StatusConflict || probes != 0 {
		t.Fatalf("stale request returned %d after %d probes", r.Code, probes)
	}
	for wantProbes := 1; wantProbes <= 2; wantProbes++ {
		r := request(http.MethodGet, "identity", true)
		var reading smartReading
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &reading) != nil ||
			reading.Health != "ok" || reading.Temperature == nil || *reading.Temperature != temperature || probes != wantProbes {
			t.Fatalf("manual check returned %d: %s after %d probes", r.Code, r.Body, probes)
		}
	}
	inventory := server.localSMARTInventory(timemachine.FormatInventory{
		Disks: []timemachine.USBDisk{{USBDevice: timemachine.USBDevice{Name: "sda"}, Partitions: []timemachine.USBDevice{}, SMART: device}},
	})
	data, err := json.Marshal(inventory)
	if err != nil || !strings.Contains(string(data), `"disks":[{"name":"sda","size":0,"partitions":[],"temperature_c":36,"smart_health":"ok"}]`) {
		t.Fatalf("unpartitioned inventory returned %s, %v", data, err)
	}
	disconnectDuringRead = true
	if r := request(http.MethodGet, "identity", true); r.Code != http.StatusConflict || probes != 3 {
		t.Fatalf("disk disconnected during probe returned %d after %d probes", r.Code, probes)
	}
	if r := request(http.MethodGet, "identity", true); r.Code != http.StatusConflict || probes != 3 {
		t.Fatalf("disconnected disk returned %d after %d probes", r.Code, probes)
	}
}
