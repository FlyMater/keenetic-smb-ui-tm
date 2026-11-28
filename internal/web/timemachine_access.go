package web

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

type backupAccess struct {
	UUID, Folder string
	Permissions  timemachine.DirectoryAccess
}

func prepareBackupAccess(target *timemachine.Target, profile, previous *config.TimeMachine, identity timemachine.Identity) (backupAccess, error) {
	plan, err := target.PlanDirectoryAccess(identity, profile.Folder == "")
	if err != nil {
		return backupAccess{}, err
	}
	if plan.UID != identity.UID {
		if err := requirePrivateGroup(profile.User, identity.GID); err != nil {
			return backupAccess{}, err
		}
		if plan.OldGID != 0 && plan.OldGID != plan.NewGID &&
			(previous == nil || previous.Folder != profile.Folder || requirePrivateGroup(previous.User, plan.OldGID) != nil) {
			return backupAccess{}, errors.New("Cannot replace the directory's existing group automatically")
		}
	}
	return backupAccess{profile.UUID, profile.Folder, plan}, nil
}

func requirePrivateGroup(user string, gid uint32) error {
	want := strconv.FormatUint(uint64(gid), 10)
	found := false
	for _, dir := range []string{"/etc", "/opt/etc"} {
		for _, kind := range []string{"passwd", "group"} {
			raw, err := os.ReadFile(filepath.Join(dir, kind))
			if errors.Is(err, os.ErrNotExist) && dir == "/opt/etc" {
				continue
			}
			if err != nil {
				return err
			}
			for _, line := range strings.Split(string(raw), "\n") {
				fields := strings.Split(line, ":")
				if len(fields) < 4 {
					continue
				}
				if kind == "passwd" && fields[3] == want {
					if fields[0] != user {
						return errors.New("Automatic write access requires a private SMB user group")
					}
					found = true
				}
				if kind == "group" && fields[2] == want {
					for _, member := range strings.Split(fields[3], ",") {
						if member != "" && member != user {
							return errors.New("Automatic write access requires a private SMB user group")
						}
					}
				}
			}
		}
	}
	if !found {
		return errors.New("Cannot verify the private SMB user group")
	}
	return nil
}

func backupAccessPath(cfg *config.Config) string {
	return filepath.Join(tmDir(cfg), "transaction", "directory-access")
}

func saveBackupAccess(cfg *config.Config, grants map[string]backupAccess) error {
	path := backupAccessPath(cfg)
	if len(grants) == 0 {
		return nil
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".directory-access-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(grants)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (s *Server) recoverBackupAccess(ctx context.Context, cfg *config.Config) error {
	raw, err := os.ReadFile(backupAccessPath(cfg))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var grants map[string]backupAccess
	if err := json.Unmarshal(raw, &grants); err != nil {
		return err
	}
	volumes, err := s.volumeInventory(ctx, cfg)
	if err != nil {
		return err
	}
	var result error
	for _, grant := range grants {
		volume, err := timemachine.Find(volumes, grant.UUID)
		if err == nil {
			var target *timemachine.Target
			target, err = timemachine.OpenTarget(volume, grant.Folder, nil)
			if err == nil {
				err = errors.Join(target.ApplyDirectoryAccess(grant.Permissions, true), target.Close())
			}
		}
		result = errors.Join(result, err)
	}
	return result
}

func restoreBackupAccess(bindings diskBindings, grants map[string]backupAccess, changed []string) error {
	var result error
	slices.Reverse(changed)
	for _, path := range changed {
		result = errors.Join(result, bindings[path].ApplyDirectoryAccess(grants[path].Permissions, true))
	}
	return result
}
