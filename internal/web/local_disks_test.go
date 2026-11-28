package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/acl"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

func TestWholeDiskSelectionRequiresSameSingleVolume(t *testing.T) {
	disk := timemachine.USBDevice{Name: "sda", ID: "disk-id"}
	part := timemachine.USBDevice{Name: "sda2", UUID: "DATA"}
	volume := timemachine.Volume{UUID: "data", Device: "sda2"}
	selected := wholeDiskSelection{Name: "sda", ID: "disk-id"}
	replaced := disk
	replaced.ID = "new-disk-id"
	raw := disk
	raw.UUID = "DATA"
	badPart := part
	badPart.Reason = "cannot read USB partition"
	for _, scenario := range []struct {
		name     string
		disk     timemachine.USBDisk
		volume   timemachine.Volume
		eligible bool
	}{
		{"single partition", timemachine.USBDisk{USBDevice: disk, Partitions: []timemachine.USBDevice{part}}, volume, true},
		{"single raw volume", timemachine.USBDisk{USBDevice: raw}, timemachine.Volume{UUID: "data", Device: "sda"}, true},
		{"EFI and data", timemachine.USBDisk{USBDevice: disk, Partitions: []timemachine.USBDevice{{Name: "sda1"}, part}}, volume, false},
		{"empty disk", timemachine.USBDisk{USBDevice: disk}, volume, false},
		{"disk replaced", timemachine.USBDisk{USBDevice: replaced, Partitions: []timemachine.USBDevice{part}}, volume, false},
		{"different mounted device", timemachine.USBDisk{USBDevice: disk, Partitions: []timemachine.USBDevice{part}}, timemachine.Volume{UUID: "data", Device: "sdb2"}, false},
		{"unavailable partition", timemachine.USBDisk{USBDevice: disk, Partitions: []timemachine.USBDevice{badPart}}, volume, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			err := validateWholeDiskVolume([]timemachine.USBDisk{scenario.disk}, selected, scenario.volume)
			if scenario.eligible && err != nil || !scenario.eligible && err != errWholeDiskVolume {
				t.Fatalf("validateWholeDiskVolume returned %v (eligible %t)", err, scenario.eligible)
			}
		})
	}
}

func TestUSBPublicationNames(t *testing.T) {
	for _, tt := range []struct{ label, want string }{
		{" Time Machine ", "USB-Time-Machine"},
		{"Архив / фото", "USB-Архив-фото"},
		{"../#[\\%]", "USB-Disk"},
		{"", "USB-Disk"},
	} {
		if got := usbPublicationName(tt.label); got != tt.want {
			t.Errorf("USB name for %q = %q, want %q", tt.label, got, tt.want)
		}
	}
	cfg := config.Default()
	cfg.SMB.SharePath = t.TempDir()
	cfg.LocalDisks = []config.LocalDisk{{UUID: "first", Directory: "USB-Archive"}}
	cfg.Folders = []config.Folder{{Path: "usb-archive-2/files"}}
	if err := os.Mkdir(filepath.Join(cfg.SMB.SharePath, "USB-Archive-3"), 0755); err != nil {
		t.Fatal(err)
	}
	name, err := (&Server{}).newLocalDirectory(cfg, "USB-Archive")
	if err != nil || name != "USB-Archive-4" {
		t.Fatalf("allocated %q, %v", name, err)
	}
}

func TestLegacyUSBDirectoryMigrationKeepsFolderRules(t *testing.T) {
	disk := config.LocalDisk{UUID: "ABC-123", Directory: "local-abc-123", Publish: true}
	if !legacyUSBDirectory(disk) {
		t.Fatal("saved UUID-based directory was not selected for migration")
	}
	cfg := config.Default()
	rule := acl.Rule{User: "backup", Access: string(acl.ReadWrite), Inherit: true}
	cfg.Folders = []config.Folder{
		{Path: disk.Directory, Name: "My Archive", Enabled: true, Rules: []acl.Rule{rule}},
		{Path: disk.Directory + "/photos/2025", Enabled: true, Rules: []acl.Rule{rule}},
		{Path: disk.Directory + "-other/photos", Enabled: true},
	}
	moveUSBFolderRules(cfg, disk.Directory, "USB-Archive")
	if cfg.Folders[0].Path != "USB-Archive" || cfg.Folders[0].Name != "My Archive" ||
		cfg.Folders[1].Path != "USB-Archive/photos/2025" || cfg.Folders[2].Path != disk.Directory+"-other/photos" ||
		cfg.Folders[0].Rules[0] != rule || cfg.Folders[1].Rules[0] != rule {
		t.Fatalf("unexpected migrated folder rules: %+v", cfg.Folders)
	}
	disk.Directory = "USB-Archive"
	if legacyUSBDirectory(disk) {
		t.Fatal("the new name would be migrated a second time")
	}
}

func TestLocalDisksPreserveLegacyBackupWithoutPublishingUSB(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.ConfigFile = filepath.Join(t.TempDir(), "config.json")
	cfg.TimeMachine = &config.TimeMachine{
		Enabled: true, UUID: "BACKUP-1", Folder: "mac", Share: "Mac Backup", User: "tm_user",
		LimitGiB: 200, Bonjour: true,
	}
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/local-disks", nil)
	req.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
	res := httptest.NewRecorder()
	server.http.Handler.ServeHTTP(res, req)
	var result struct {
		Disks []config.LocalDisk `json:"disks"`
	}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &result) != nil {
		t.Fatalf("unexpected disk response %d: %s", res.Code, res.Body)
	}
	if len(result.Disks) != 1 || result.Disks[0].Publish || result.Disks[0].UUID != "BACKUP-1" ||
		result.Disks[0].TimeMachine == nil || *result.Disks[0].TimeMachine != *cfg.TimeMachine {
		t.Fatalf("legacy backup settings were changed: %+v", result.Disks)
	}
	if cfg.LocalDisks != nil {
		t.Fatal("listing the available disks changed the configuration")
	}
}

func TestLocalDisksReportsSMBConnectionURLs(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.ConfigFile = filepath.Join(t.TempDir(), "config.json")
	cfg.SMB.SharePath = t.TempDir()
	cfg.SMB.ListenIP = "192.168.1.250"
	cfg.LocalDisks = []config.LocalDisk{
		{UUID: "named", Directory: "local-named", Publish: true, TimeMachine: &config.TimeMachine{Enabled: true, Share: "Mac Backup"}},
		{UUID: "aggregate", Directory: "local-aggregate", Publish: true},
		{UUID: "offline", Directory: "local-offline", Publish: true},
	}
	cfg.Folders = []config.Folder{{Path: "local-named", Name: "USB Archive", Enabled: true,
		Rules: []acl.Rule{{User: "admin", Access: string(acl.ReadOnly)}}}}
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	server.tm.bindings = diskBindings{
		filepath.Join(cfg.SMB.SharePath, "local-named"):     &timemachine.Target{},
		filepath.Join(cfg.SMB.SharePath, "local-aggregate"): &timemachine.Target{},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/local-disks", nil)
	req.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
	res := httptest.NewRecorder()
	server.http.Handler.ServeHTTP(res, req)
	var result struct {
		Diagnostics map[string]map[string]any `json:"diagnostics"`
	}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &result) != nil {
		t.Fatalf("unexpected disk response %d: %s", res.Code, res.Body)
	}
	if got := result.Diagnostics["named"]["publication_smb_url"]; got != "smb://192.168.1.250/USB%20Archive" {
		t.Errorf("unexpected direct share URL: %v", got)
	}
	if got := result.Diagnostics["named"]["smb_url"]; got != "smb://192.168.1.250/Mac%20Backup" {
		t.Errorf("unexpected Time Machine URL: %v", got)
	}
	if got := result.Diagnostics["aggregate"]["publication_smb_url"]; got != "smb://192.168.1.250/all/local-aggregate" {
		t.Errorf("unexpected aggregate URL: %v", got)
	}
	if got := result.Diagnostics["offline"]["publication_smb_url"]; got != nil {
		t.Errorf("offline disk has a publication URL: %v", got)
	}
	cfg.SMB.Ports = "1445"
	if got := server.smbResourceURL("USB Archive"); got != "smb://192.168.1.250:1445/USB%20Archive" {
		t.Errorf("unexpected alternate-port URL: %v", got)
	}
}

func TestLocalDiskEditsRequireExplicitPublication(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.ConfigFile = filepath.Join(t.TempDir(), "config.json")
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	send := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/local-disks", strings.NewReader(body))
		req.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
		res := httptest.NewRecorder()
		server.http.Handler.ServeHTTP(res, req)
		return res
	}
	res := send(`{"disks":[{"uuid":"A","publish":false,"time_machine":{"enabled":true}}]}`)
	if res.Code != http.StatusUnprocessableEntity || !strings.Contains(res.Body.String(), "publish the USB disk") {
		t.Fatalf("backup without an SMB selection returned %d: %s", res.Code, res.Body)
	}
	res = send(`{"disks":[{"uuid":"A","publish":false},{"uuid":"a","publish":false}]}`)
	if res.Code != http.StatusUnprocessableEntity || !strings.Contains(res.Body.String(), "duplicate USB volume UUID") {
		t.Fatalf("duplicate UUID returned %d: %s", res.Code, res.Body)
	}
	res = send(`{"disks":[{"uuid":"unused","publish":false}]}`)
	if res.Code != http.StatusOK || len(cfg.LocalDisks) != 0 {
		t.Fatalf("unselected disk was persisted: %d, %+v", res.Code, cfg.LocalDisks)
	}
}

func TestDiskSharesWithdrawOnlyMissingDisk(t *testing.T) {
	cfg := config.Default()
	cfg.LocalDisks = []config.LocalDisk{
		{UUID: "one", Directory: "local-one", Publish: true, TimeMachine: &config.TimeMachine{Enabled: true}},
		{UUID: "two", Directory: "local-two", Publish: true, TimeMachine: &config.TimeMachine{Enabled: true}},
	}
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	path := filepath.Join(cfg.SMB.SharePath, "local-two")
	tm := backupPath(cfg, "two")
	backups, ordinary := server.diskShares(cfg, diskBindings{
		path: &timemachine.Target{}, tm: &timemachine.Target{},
	})
	if len(backups) != 1 || backups["two"] != tm || len(ordinary) != 1 || !ordinary["local-two"] {
		t.Fatalf("unexpected active exports: %v, %v", backups, ordinary)
	}
	if len(cfg.LocalDisks) != 2 || !cfg.LocalDisks[0].Publish || !cfg.LocalDisks[0].TimeMachine.Enabled {
		t.Fatal("temporary disconnect removed the disk selection")
	}
}

func TestBackupParentsAllowTraversalWithoutOpeningPrivateState(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.DataDir = t.TempDir()
	parent := tmDir(cfg)
	private := filepath.Join(parent, "transaction")
	if err := os.MkdirAll(private, 0700); err != nil {
		t.Fatal(err)
	}
	if err := prepareBackupParents(cfg); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{
		parent: 0711, filepath.Join(parent, "volumes"): 0711, private: 0700,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s: got %o, want %o", path, info.Mode().Perm(), want)
		}
	}
	cfg.Paths.DataDir = t.TempDir()
	if err := os.Symlink(parent, tmDir(cfg)); err != nil {
		t.Fatal(err)
	}
	if err := prepareBackupParents(cfg); err == nil {
		t.Fatal("accepted a symlink in a managed backup path")
	}
}
