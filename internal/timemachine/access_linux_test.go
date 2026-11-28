package timemachine

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestBackupDirectoryAccessIsNotRecursiveAndCanBeRestored(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires the disposable Linux root fixture")
	}
	mounts, err := currentMounts()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0775); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(root, "existing")
	if err := os.WriteFile(entry, []byte("backup data"), 0600); err != nil {
		t.Fatal(err)
	}
	volume := Volume{MountPoint: root, mount: coveringMount(mounts, root)}
	target, err := OpenTarget(volume, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	stat := func(path string) syscall.Stat_t {
		t.Helper()
		var result syscall.Stat_t
		if err := syscall.Stat(path, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before, child := stat(root), stat(entry)
	plan, err := target.PlanDirectoryAccess(Identity{UID: 12345, GID: 12345}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := stat(root); got.Gid != before.Gid || got.Mode != before.Mode {
		t.Fatal("planning changed the directory")
	}
	if err := target.ApplyDirectoryAccess(plan, false); err != nil {
		t.Fatal(err)
	}
	if got := stat(root); got.Uid != before.Uid || got.Gid != 12345 || got.Mode&07777 != 01775 {
		t.Fatalf("unexpected directory owner or mode: uid=%d gid=%d mode=%o", got.Uid, got.Gid, got.Mode)
	}
	if got := stat(entry); got.Uid != child.Uid || got.Gid != child.Gid || got.Mode != child.Mode {
		t.Fatal("grant changed an existing file")
	}
	if err := target.ApplyDirectoryAccess(plan, true); err != nil {
		t.Fatal(err)
	}
	if err := target.ApplyDirectoryAccess(plan, true); err != nil {
		t.Fatal(err)
	}
	if got := stat(root); got.Uid != before.Uid || got.Gid != before.Gid || got.Mode != before.Mode {
		t.Fatal("rollback did not restore the original directory")
	}
}
