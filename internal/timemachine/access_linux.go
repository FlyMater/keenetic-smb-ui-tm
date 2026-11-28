package timemachine

import (
	"errors"
	"syscall"
)

func (t *Target) PlanDirectoryAccess(identity Identity, root bool) (DirectoryAccess, error) {
	if identity.UID == 0 || identity.GID == 0 {
		return DirectoryAccess{}, ErrDirectoryWrite
	}
	var stat syscall.Stat_t
	if err := syscall.Fstat(int(t.file.Fd()), &stat); err != nil {
		return DirectoryAccess{}, err
	}
	mode := uint32(stat.Mode) & 07777
	plan := DirectoryAccess{Inode: uint64(stat.Ino), UID: stat.Uid, OldGID: stat.Gid, NewGID: stat.Gid, OldMode: mode, NewMode: mode}
	if stat.Uid == identity.UID {
		plan.NewMode |= 0700
	} else {
		plan.NewGID = identity.GID
		plan.NewMode |= 0070
		if root {
			// Keep the volume owner and protect existing top-level entries
			// from deletion by the newly authorized user.
			plan.NewMode |= syscall.S_ISVTX
		}
	}
	if plan.NewMode == plan.OldMode && plan.NewGID == plan.OldGID {
		return DirectoryAccess{}, ErrDirectoryWrite
	}
	return plan, nil
}

func (t *Target) ApplyDirectoryAccess(plan DirectoryAccess, restore bool) error {
	fd := int(t.file.Fd())
	var stat syscall.Stat_t
	if err := syscall.Fstat(fd, &stat); err != nil {
		return err
	}
	mode := uint32(stat.Mode) & 07777
	// Some filesystems clear the set-ID bits when chgrp succeeds, before the
	// subsequent chmod can restore them.
	oldModeAfterChgrp := plan.OldMode &^ (syscall.S_ISUID | syscall.S_ISGID)
	if uint64(stat.Ino) != plan.Inode || stat.Uid != plan.UID ||
		(stat.Gid != plan.OldGID && (stat.Gid != plan.NewGID || !restore)) ||
		(mode != plan.OldMode && (!restore || mode != plan.NewMode && mode != oldModeAfterChgrp)) {
		return errors.New("backup directory changed since its permissions were recorded")
	}
	gid, wantedMode := plan.NewGID, plan.NewMode
	if restore {
		gid, wantedMode = plan.OldGID, plan.OldMode
	}
	if gid == stat.Gid && wantedMode == mode {
		return nil
	}
	if gid != stat.Gid {
		if err := syscall.Fchown(fd, -1, int(gid)); err != nil {
			return err
		}
	}
	if err := syscall.Fchmod(fd, wantedMode); err != nil {
		return err
	}
	if err := syscall.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Gid != gid || uint32(stat.Mode)&07777 != wantedMode {
		return errors.New("USB filesystem did not retain the requested directory permissions")
	}
	return t.file.Sync()
}
