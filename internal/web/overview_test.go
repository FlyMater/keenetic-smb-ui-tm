package web

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/acl"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/shares"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

func TestOverviewDiskPaths(t *testing.T) {
	root := t.TempDir()
	path := func(dir string) string { return filepath.Join(root, dir) }
	cfg := config.Default()
	cfg.SMB.SharePath = root
	cfg.SMB.Users = []config.User{{Name: "reader", Enabled: true}}
	cfg.Remotes = []config.Remote{
		{Name: "Archive", Enabled: true},
		{Name: "Private", Enabled: true},
		{Name: "Offline", Enabled: true},
		{Name: "Disabled"},
	}
	cfg.LocalDisks = []config.LocalDisk{
		{UUID: "disconnected", Directory: "USB-Disconnected", Publish: true},
	}
	for _, dir := range []string{"Archive/photos", "Offline", "USB-Disconnected"} {
		if err := os.MkdirAll(path(dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Folders = []config.Folder{{
		Path: "Archive/photos", Name: "Photos", Enabled: true,
		Rules: []acl.Rule{{User: "reader", Access: string(acl.ReadOnly)}},
	}}
	s := &Server{cfg: cfg, shares: shares.New(cfg)}
	s.tm.bindings = diskBindings{path("USB-Disconnected"): &timemachine.Target{}}
	remotes := []shares.Status{
		{Target: path("Archive"), Mounted: true},
		{Target: path("Private"), Mounted: true},
		{Target: path("Offline")},
		{Target: path("Disabled"), Mounted: true},
	}

	if got, want := s.overviewDiskPaths(root, remotes), []string{root, path("Archive"), path("Private")}; !slices.Equal(got, want) {
		t.Fatalf("aggregate disk paths = %v, want %v", got, want)
	}
	cfg.SMB.AggregateDisabled = true
	if got, want := s.overviewDiskPaths(root, remotes), []string{path("Archive")}; !slices.Equal(got, want) {
		t.Fatalf("folder share disk paths = %v, want %v", got, want)
	}
}
