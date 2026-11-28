package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/acl"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/samba"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

var (
	errForgetInventory = errors.New("Cannot verify whether the saved USB volume is connected")
	errForgetConnected = errors.New("The saved USB volume is connected or still published")
)

func (s *Server) handleForgetLocalDisk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var request struct {
		UUID string `json:"uuid"`
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if media != "application/json" || decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF ||
		request.UUID == "" || strings.TrimSpace(request.UUID) != request.UUID {
		tmError(w, errors.New("Invalid saved USB volume request"), http.StatusBadRequest)
		return
	}
	if findDisk(s.cfg, request.UUID).UUID == "" {
		tmError(w, errors.New("The saved USB volume no longer exists"), http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 45*time.Second)
	defer cancel()
	probe, done := context.WithTimeout(ctx, 12*time.Second)
	defer done()
	volumes, err := s.volumeInventory(probe, s.cfg)
	if err != nil {
		tmError(w, errors.Join(errForgetInventory, err), http.StatusServiceUnavailable)
		return
	}
	inventory, err := s.formatter.Inventory(probe)
	if err != nil || !diskUUIDInventoryComplete(inventory) {
		tmError(w, errors.Join(errForgetInventory, err), http.StatusServiceUnavailable)
		return
	}
	if !s.canForgetDisk(findDisk(s.cfg, request.UUID), volumes, inventory) {
		tmError(w, errForgetConnected, http.StatusConflict)
		return
	}
	if err := s.forgetSavedDisks(ctx, []string{request.UUID}); err != nil {
		tmError(w, err, http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, map[string]bool{"forgotten": true})
}

func diskUUIDInventoryComplete(inventory timemachine.FormatInventory) bool {
	if inventory.UUIDProbeUnavailable {
		return false
	}
	for _, disks := range [][]timemachine.USBDisk{inventory.Disks, inventory.ExcludedDisks} {
		for _, disk := range disks {
			if disk.Reason != "" || slices.ContainsFunc(disk.Partitions, func(device timemachine.USBDevice) bool { return device.Reason != "" }) {
				return false
			}
		}
	}
	return true
}

func (s *Server) forgettableDisks(volumes []timemachine.Volume, inventory timemachine.FormatInventory) []string {
	var uuids []string
	for _, disk := range s.cfg.Disks() {
		if s.canForgetDisk(disk, volumes, inventory) {
			uuids = append(uuids, disk.UUID)
		}
	}
	return uuids
}

func (s *Server) canForgetDisk(disk config.LocalDisk, volumes []timemachine.Volume, inventory timemachine.FormatInventory) bool {
	if disk.UUID == "" || s.hasSavedDiskBinding(s.cfg, disk) || slices.ContainsFunc(volumes, func(volume timemachine.Volume) bool {
		return strings.EqualFold(volume.UUID, disk.UUID)
	}) {
		return false
	}
	for _, disks := range [][]timemachine.USBDisk{inventory.Disks, inventory.ExcludedDisks} {
		for _, physical := range disks {
			if strings.EqualFold(physical.UUID, disk.UUID) || slices.ContainsFunc(physical.Partitions, func(device timemachine.USBDevice) bool {
				return strings.EqualFold(device.UUID, disk.UUID)
			}) {
				return false
			}
		}
	}
	return true
}

func (s *Server) hasSavedDiskBinding(cfg *config.Config, disk config.LocalDisk) bool {
	path := backupPath(cfg, strings.ToLower(disk.UUID))
	if s.tm.bindings[path] != nil || slices.Contains(s.tm.mounts, path) {
		return true
	}
	if disk.Directory == "" {
		return false
	}
	path = filepath.Join(cfg.SMB.SharePath, disk.Directory)
	return s.tm.bindings[path] != nil || slices.Contains(s.tm.mounts, path)
}

func (s *Server) forgetSavedDisks(ctx context.Context, uuids []string) error {
	if len(uuids) == 0 {
		return nil
	}
	wanted := make(map[string]bool, len(uuids))
	for _, uuid := range uuids {
		if uuid != "" {
			wanted[strings.ToLower(uuid)] = true
		}
	}
	old := s.cfg.Snapshot()
	next := s.cfg.Snapshot()
	for _, disk := range old.Disks() {
		if wanted[strings.ToLower(disk.UUID)] && s.hasSavedDiskBinding(&old, disk) {
			return errForgetConnected
		}
	}
	reservedDirs := make(map[string]bool, len(old.Remotes))
	for _, remote := range old.Remotes {
		reservedDirs[s.shares.Directory(remote)] = true
	}
	entries, err := os.ReadDir(old.SMB.SharePath)
	for _, entry := range entries {
		reservedDirs[entry.Name()] = true
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		for _, disk := range old.Disks() {
			reservedDirs[disk.Directory] = true
		}
	}
	if !removeSavedDiskConfig(&next, wanted, reservedDirs) {
		return nil
	}
	beforeBackups, beforeLocal := s.diskShares(&old, s.tm.bindings)
	afterBackups, afterLocal := s.diskShares(&next, s.tm.bindings)
	if s.smb.Running() && samba.RenderDisks(&old, beforeBackups, beforeLocal) != samba.RenderDisks(&next, afterBackups, afterLocal) {
		if err := s.validateDiskLayout(&next); err != nil {
			return err
		}
		if err := s.smb.CheckConflicts(ctx, &next, tmEnabled(&next)); err != nil {
			return err
		}
		tx, err := tmTransaction(&old)
		if err != nil {
			return err
		}
		if err := s.applySMBSettings(ctx, &old, &next, tx, s.installSMBSettings); err != nil {
			return err
		}
	} else if err := s.cfg.Update(func(cfg *config.Config) error {
		cfg.LocalDisks, cfg.TimeMachine, cfg.Folders = next.LocalDisks, next.TimeMachine, next.Folders
		return nil
	}); err != nil {
		return err
	}
	for uuid := range wanted {
		delete(s.tm.diskErrors, uuid)
	}
	return nil
}

func savedDiskRoot(dir string) string {
	if dir != acl.CleanPath(dir) || dir == "." || dir == ".." || strings.Contains(dir, "/") {
		return ""
	}
	return strings.ToLower(dir)
}

func removeSavedDiskConfig(cfg *config.Config, wanted map[string]bool, reservedDirs map[string]bool) bool {
	dirs := map[string]bool{}
	changed := false
	cfg.LocalDisks = slices.DeleteFunc(cfg.LocalDisks, func(disk config.LocalDisk) bool {
		if !wanted[strings.ToLower(disk.UUID)] {
			return false
		}
		if dir := savedDiskRoot(disk.Directory); dir != "" {
			dirs[dir] = true
		}
		changed = true
		return true
	})
	if cfg.TimeMachine != nil && wanted[strings.ToLower(cfg.TimeMachine.UUID)] {
		cfg.TimeMachine = nil
		changed = true
	}
	for _, disk := range cfg.LocalDisks {
		delete(dirs, strings.ToLower(acl.CleanPath(disk.Directory)))
	}
	for dir := range reservedDirs {
		delete(dirs, strings.ToLower(acl.CleanPath(dir)))
	}
	cfg.Folders = slices.DeleteFunc(cfg.Folders, func(folder config.Folder) bool {
		root, _, _ := strings.Cut(acl.CleanPath(folder.Path), "/")
		return dirs[strings.ToLower(root)]
	})
	return changed
}
