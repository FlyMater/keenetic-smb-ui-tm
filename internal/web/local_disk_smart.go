package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

type localSMARTDisk struct {
	timemachine.USBDisk
	SMARTID string `json:"smart_id,omitempty"`
	smartReading
}

type localSMARTInventory struct {
	timemachine.FormatInventory
	Disks []localSMARTDisk `json:"disks"`
}

func (s *Server) localSMARTInventory(inventory timemachine.FormatInventory) localSMARTInventory {
	disks := make([]localSMARTDisk, 0, len(inventory.Disks))
	for _, disk := range inventory.Disks {
		disks = append(disks, localSMARTDisk{disk, disk.SMART.Token(), s.smart.cached(disk.SMART)})
	}
	return localSMARTInventory{FormatInventory: inventory, Disks: disks}
}

var errSMARTDiskChanged = errors.New("USB SMART disk changed or disconnected. Refresh the disk list.")

func (s *Server) localDiskSMART(resolve func(string, string) timemachine.SMARTDevice, probe smartProbe) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.requireAuthentication(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !s.operations.TryRLock() {
			tmError(w, errors.New("Storage operation in progress. Retry the SMART check later."), http.StatusConflict)
			return
		}
		defer s.operations.RUnlock()
		query := r.URL.Query()
		name, token := query.Get("disk"), query.Get("id")
		device := resolve(name, token)
		if device.Path == "" {
			tmError(w, errSMARTDiskChanged, http.StatusConflict)
			return
		}

		// Allow a running background poll to finish before issuing the manual one.
		ctx, cancel := context.WithTimeout(r.Context(), 2*smartTimeout+time.Second)
		defer cancel()
		reading, err := s.smart.check(ctx, device, probe)
		if err != nil {
			tmError(w, errors.New("SMART check timed out. Retry later."), http.StatusGatewayTimeout)
			return
		}
		if resolve(name, token) != device {
			tmError(w, errSMARTDiskChanged, http.StatusConflict)
			return
		}
		writeJSON(w, reading)
	}
}
