package web

import (
	"context"
	"errors"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

func TestDiskScanKeepsRunningSambaDuringInventoryErrors(t *testing.T) {
	cfg := config.Default()
	cfg.SMB.Enabled = true
	cfg.Remotes = nil
	cfg.LocalDisks = []config.LocalDisk{{UUID: "backup-uuid", Directory: "USB-Backup", Publish: true}}
	const publication = "/share/USB-Backup"
	previous := &timemachine.Target{MountID: "42", Inode: 12}
	// Leave the Samba manager nil so the test fails if the scan enters any
	// code that modifies the running server. No mounts are needed.
	s := &Server{cfg: cfg, tm: timeMachineRuntime{
		bindings: diskBindings{publication: previous},
		mounts:   []string{publication},
	}}
	ctx := context.Background()
	for _, step := range []struct {
		name      string
		next      diskBindings
		statuses  map[string]string
		err       error
		inventory string
	}{
		{name: "mountinfo read failed", err: errors.New("mountinfo read failed"), inventory: "mountinfo read failed"},
		{name: "mountinfo recovered but UUID probe timed out",
			next: diskBindings{publication: {MountID: "42", Inode: 12}}, statuses: map[string]string{"backup-uuid": "blkid timeout"}},
		{name: "UUID probe recovered", next: diskBindings{publication: {MountID: "42", Inode: 12}}},
	} {
		t.Run(step.name, func(t *testing.T) {
			if err := s.applyDiskScan(ctx, cfg, step.next, step.statuses, step.err, false, false, true); err != nil {
				t.Fatal(err)
			}
			if s.tm.bindings[publication] != previous || len(s.tm.mounts) != 1 || s.tm.mounts[0] != publication {
				t.Fatal("existing SMB bindings changed")
			}
			if s.tm.inventoryError != step.inventory || s.tm.diskErrors["backup-uuid"] != step.statuses["backup-uuid"] {
				t.Fatalf("unexpected diagnostics: inventory=%q disks=%v", s.tm.inventoryError, s.tm.diskErrors)
			}
		})
	}
}
