package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

func TestForgetSavedDisksLeavesCurrentTimeMachineAndFiles(t *testing.T) {
	cfg := config.Default()
	root := t.TempDir()
	cfg.Paths.ConfigFile = filepath.Join(root, "config.json")
	cfg.Paths.DataDir = t.TempDir()
	cfg.SMB.SharePath = t.TempDir()
	active := config.LocalDisk{UUID: "fresh", Directory: "USB-TimeMachine-2", Publish: true,
		TimeMachine: &config.TimeMachine{UUID: "fresh", Enabled: true, Share: "TimeMachine"}}
	old := config.LocalDisk{UUID: "d86f02b0-0f83-3f17-a488-acb99700dad3", Directory: "USB-Old"}
	old2 := config.LocalDisk{UUID: "bbecd818-a83c-32ca-9be1-14872984843e", Directory: "USB-TimeMachine"}
	cfg.LocalDisks = []config.LocalDisk{old, old2, active}
	cfg.Folders = []config.Folder{{Path: ""}, {Path: "usb-old"}, {Path: "USB-Old/a/b"}, {Path: "USB-TimeMachine/backups"}, {Path: "USB-TimeMachine-2/photo"}}
	marker := filepath.Join(cfg.SMB.SharePath, "keep.bin")
	if err := os.WriteFile(marker, []byte("leave intact"), 0600); err != nil {
		t.Fatal(err)
	}
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()

	// Simulate a configuration write failure after formatting, then retry.
	cfg.Paths.ConfigFile = filepath.Join(marker, "config.json")
	if err := server.forgetSavedDisks(context.Background(), []string{old.UUID, old2.UUID}); err == nil {
		t.Fatal("expected save failure")
	}
	if len(cfg.LocalDisks) != 3 || len(cfg.Folders) != 5 {
		t.Fatalf("failed save changed in-memory settings: %+v %+v", cfg.LocalDisks, cfg.Folders)
	}
	cfg.Paths.ConfigFile = filepath.Join(root, "config.json")
	if err := server.forgetSavedDisks(context.Background(), []string{strings.ToUpper(old.UUID), old2.UUID}); err != nil {
		t.Fatal(err)
	}
	if len(cfg.LocalDisks) != 1 || !reflect.DeepEqual(cfg.LocalDisks[0], active) ||
		len(cfg.Folders) != 2 || cfg.Folders[0].Path != "" || cfg.Folders[1].Path != "USB-TimeMachine-2/photo" {
		t.Fatalf("cleanup changed unrelated settings: %+v %+v", cfg.LocalDisks, cfg.Folders)
	}
	data, err := os.ReadFile(cfg.Paths.ConfigFile)
	var saved config.Config
	if err != nil || json.Unmarshal(data, &saved) != nil || !reflect.DeepEqual(saved.LocalDisks, cfg.LocalDisks) {
		t.Fatalf("cleanup was not persisted: %v", err)
	}
	if actual, err := os.ReadFile(marker); err != nil || string(actual) != "leave intact" {
		t.Fatalf("cleanup affected files: %v %q", err, actual)
	}
}

func TestForgetSavedDiskKeepsSharedDirectoryRules(t *testing.T) {
	cfg := config.Default()
	cfg.LocalDisks = []config.LocalDisk{{UUID: "old", Directory: "USB-Shared"}, {UUID: "offline", Directory: "usb-shared"}}
	cfg.TimeMachine = &config.TimeMachine{UUID: "LEGACY"}
	cfg.Folders = []config.Folder{{Path: "USB-Shared/nested"}, {Path: "USB-Unrelated"}}
	if !removeSavedDiskConfig(cfg, map[string]bool{"old": true, "legacy": true}, nil) ||
		cfg.TimeMachine != nil || len(cfg.LocalDisks) != 1 || len(cfg.Folders) != 2 {
		t.Fatalf("shared folder rules or legacy destination handled incorrectly: %+v", cfg.Disks())
	}
}

func TestForgetSavedDiskChecksPhysicalAndPublishedVolumes(t *testing.T) {
	cfg := config.Default()
	disk := config.LocalDisk{UUID: "saved", Directory: "USB-Archive"}
	server := &Server{cfg: cfg}
	physical := timemachine.USBDisk{Partitions: []timemachine.USBDevice{{UUID: "SAVED"}}}
	if !server.canForgetDisk(disk, nil, timemachine.FormatInventory{}) {
		t.Fatal("unavailable record not eligible")
	}
	if server.canForgetDisk(disk, nil, timemachine.FormatInventory{Disks: []timemachine.USBDisk{physical}}) ||
		server.canForgetDisk(disk, nil, timemachine.FormatInventory{ExcludedDisks: []timemachine.USBDisk{physical}}) ||
		server.canForgetDisk(disk, []timemachine.Volume{{UUID: "Saved"}}, timemachine.FormatInventory{}) {
		t.Fatal("connected volume marked forgettable")
	}
	server.tm.mounts = []string{filepath.Join(cfg.SMB.SharePath, disk.Directory)}
	if server.canForgetDisk(disk, nil, timemachine.FormatInventory{}) {
		t.Fatal("still-published volume marked forgettable")
	}
	physical.Partitions[0].Reason = "probe failed"
	if diskUUIDInventoryComplete(timemachine.FormatInventory{Disks: []timemachine.USBDisk{physical}}) ||
		diskUUIDInventoryComplete(timemachine.FormatInventory{UUIDProbeUnavailable: true}) {
		t.Fatal("incomplete UUID probe was treated as reliable")
	}
}

func TestRetiredFormatUUIDsFromConfirmedPartitions(t *testing.T) {
	cfg := config.Default()
	cfg.LocalDisks = []config.LocalDisk{{UUID: "data"}, {UUID: "efi"}, {UUID: "disconnected"}, {UUID: "new"}}
	partition := []timemachine.USBDevice{{UUID: "Data"}}
	whole := append(partition, timemachine.USBDevice{UUID: "EFI"}, timemachine.USBDevice{UUID: "NEW"})
	if got := retiredFormatUUIDs(cfg, partition, "new"); !reflect.DeepEqual(got, []string{"data"}) {
		t.Fatalf("single partition retired %v", got)
	}
	if got := retiredFormatUUIDs(cfg, whole, "new"); !reflect.DeepEqual(got, []string{"data", "efi"}) {
		t.Fatalf("whole disk retired %v", got)
	}
}

func TestForgetSavedDiskRouteRequiresWriteAccess(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.DataDir = t.TempDir()
	cfg.Web.ReadOnly = true
	cfg.LocalDisks = []config.LocalDisk{{UUID: "saved"}}
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	for _, test := range []struct {
		auth bool
		code int
	}{{false, 401}, {true, 403}} {
		req := httptest.NewRequest(http.MethodPost, "/api/local-disks/forget", strings.NewReader(`{"uuid":"saved"}`))
		req.Header.Set("Content-Type", "application/json")
		if test.auth {
			req.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
		}
		res := httptest.NewRecorder()
		server.http.Handler.ServeHTTP(res, req)
		if res.Code != test.code || len(cfg.LocalDisks) != 1 {
			t.Fatalf("unauthorized cleanup returned %d, want %d", res.Code, test.code)
		}
	}
}
