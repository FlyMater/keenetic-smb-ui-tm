package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/acl"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/samba"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

type localDiskEdit struct {
	UUID         string              `json:"uuid"`
	Publish      bool                `json:"publish"`
	TimeMachine  *timeMachineRequest `json:"time_machine,omitempty"`
	WholeDisk    *wholeDiskSelection `json:"whole_disk,omitempty"`
	formatted    *timemachine.FormatResult
	renameLegacy bool
}

type wholeDiskSelection struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

var errWholeDiskVolume = errors.New("The USB disk changed or no longer has exactly one available volume")

func validateWholeDiskVolume(disks []timemachine.USBDisk, selection wholeDiskSelection, volume timemachine.Volume) error {
	if selection.Name == "" || selection.ID == "" || volume.UUID == "" {
		return errWholeDiskVolume
	}
	for _, disk := range disks {
		if disk.Name != selection.Name || disk.ID != selection.ID {
			continue
		}
		device := disk.USBDevice
		switch len(disk.Partitions) {
		case 0:
		case 1:
			device = disk.Partitions[0]
		default:
			return errWholeDiskVolume
		}
		if device.Reason == "" && strings.EqualFold(device.UUID, volume.UUID) &&
			(volume.Device == "" || volume.Device == device.Name) {
			return nil
		}
	}
	return errWholeDiskVolume
}

type localDiskRequest struct {
	Disks []localDiskEdit `json:"disks"`
}

func (s *Server) handleLocalDisks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		volumes, err := s.volumeInventory(ctx, s.cfg)
		response := map[string]any{
			"volumes": volumes, "disks": s.cfg.Disks(), "users": timeMachineUsers(s.cfg),
			"legacy": s.timeMachineLegacyPreview(ctx), "share": s.cfg.SMB.ShareName,
			"readonly": s.cfg.Web.ReadOnly,
		}
		_, active := s.diskShares(s.cfg, s.tm.bindings)
		folderShares := samba.FolderShares(s.cfg, active)
		response["folder_shares"] = folderShares
		planned := s.remoteDirectories(s.cfg)
		for _, disk := range s.cfg.Disks() {
			if disk.Publish {
				planned[disk.Directory] = true
			}
		}
		response["occupied_folder_shares"] = samba.FolderShares(s.cfg, planned)
		formatCtx, stopFormat := context.WithTimeout(ctx, 8*time.Second)
		if inventory, formatErr := s.formatter.Inventory(formatCtx); formatErr == nil {
			response["format_inventory"] = s.localSMARTInventory(inventory)
			if err == nil && !s.cfg.Web.ReadOnly && diskUUIDInventoryComplete(inventory) {
				response["forgettable_disks"] = s.forgettableDisks(volumes, inventory)
			}
		}
		stopFormat()
		if err != nil {
			response["inventory_error"] = err.Error()
		}
		diagnostics := map[string]any{}
		for _, disk := range s.cfg.Disks() {
			report := s.tmDiagnostics(disk.UUID)
			if report["published"] == true && disk.Directory != "" {
				name := folderShares[disk.Directory]
				if name == "" && !s.cfg.SMB.AggregateDisabled {
					name = s.cfg.SMB.ShareName + "/" + disk.Directory
				}
				if name != "" {
					report["publication_smb_url"] = s.smbResourceURL(name)
				}
			}
			diagnostics[strings.ToLower(disk.UUID)] = report
		}
		response["diagnostics"] = diagnostics
		writeJSON(w, response)
	case http.MethodPost:
		var request localDiskRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil || request.Disks == nil || decoder.Decode(new(any)) != io.EOF {
			tmError(w, errors.New("invalid local disk request"), http.StatusBadRequest)
			return
		}
		s.formatStatusMu.Lock()
		status := s.formatStatus
		s.formatStatusMu.Unlock()
		if len(status.retired) != 0 && slices.ContainsFunc(request.Disks, func(edit localDiskEdit) bool {
			return strings.EqualFold(status.UUID, edit.UUID) && (edit.Publish || edit.TimeMachine != nil && edit.TimeMachine.Enabled)
		}) {
			tmError(w, errors.New("Resume setup to remove the previous USB volume settings"), http.StatusConflict)
			return
		}
		timeout := 90 * time.Second
		for _, disk := range request.Disks {
			if disk.TimeMachine != nil && disk.TimeMachine.Migration != nil {
				timeout = 15 * time.Minute
			}
		}
		ctx, cancel := context.WithTimeout(s.ctx, timeout)
		defer cancel()
		if err := s.applyLocalDisks(ctx, request.Disks); err != nil {
			tmError(w, err, http.StatusUnprocessableEntity)
			return
		}
		s.markFormattedDiskPublished(request.Disks)
		writeJSON(w, map[string]string{"status": "applied"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func hasDiskSelection(cfg *config.Config) bool {
	for _, disk := range cfg.Disks() {
		if disk.Publish || disk.TimeMachine != nil && disk.TimeMachine.Enabled {
			return true
		}
	}
	return false
}

func findDisk(cfg *config.Config, uuid string) config.LocalDisk {
	for _, disk := range cfg.Disks() {
		if strings.EqualFold(disk.UUID, uuid) {
			return disk
		}
	}
	return config.LocalDisk{}
}

var diskName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._-]{0,79}$`)

func usbPublicationName(label string) string {
	words := strings.FieldsFunc(label, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	name := []rune(strings.Join(words, "-"))
	if len(name) > 42 {
		name = name[:42]
	}
	if len(name) == 0 {
		return "USB-Disk"
	}
	return "USB-" + strings.TrimRight(string(name), "-")
}

func (s *Server) newLocalDirectory(cfg *config.Config, base string) (string, error) {
	used := map[string]bool{}
	for _, remote := range cfg.Remotes {
		used[strings.ToLower(s.shares.Directory(remote))] = true
	}
	for _, disk := range cfg.Disks() {
		used[strings.ToLower(disk.Directory)] = true
	}
	for _, folder := range cfg.Folders {
		name, _, _ := strings.Cut(acl.CleanPath(folder.Path), "/")
		used[strings.ToLower(name)] = true
	}
	items, err := os.ReadDir(cfg.SMB.SharePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for _, item := range items {
		used[strings.ToLower(item.Name())] = true
	}
	name := base
	for suffix := 2; used[strings.ToLower(name)]; suffix++ {
		name = fmt.Sprintf("%s-%d", base, suffix)
	}
	return name, nil
}

func legacyUSBDirectory(disk config.LocalDisk) bool {
	return strings.EqualFold(disk.Directory, "local-"+disk.UUID) || strings.HasPrefix(disk.Directory, "local-USB-")
}

func moveUSBFolderRules(cfg *config.Config, previous, current string) {
	for i := range cfg.Folders {
		folder := &cfg.Folders[i]
		root, relative, nested := strings.Cut(acl.CleanPath(folder.Path), "/")
		if !strings.EqualFold(root, previous) {
			continue
		}
		folder.Path = current
		if nested {
			folder.Path += "/" + relative
		}
	}
}

func (s *Server) migrateUSBDirectories(ctx context.Context) error {
	if s.tm.paused || !s.cfg.SMB.Enabled {
		return nil
	}
	var edits []localDiskEdit
	for _, disk := range s.cfg.LocalDisks {
		if disk.Publish && legacyUSBDirectory(disk) {
			edits = append(edits, localDiskEdit{UUID: disk.UUID, Publish: true, renameLegacy: true})
		}
	}
	return s.applyLocalDisks(ctx, edits)
}

func (s *Server) validateDiskLayout(cfg *config.Config) error {
	root := filepath.Clean(cfg.SMB.SharePath)
	if timemachine.Contains("/tmp/mnt", root) || timemachine.Contains(root, "/tmp/mnt") {
		return errors.New("aggregate is on USB storage or contains USB mount paths")
	}
	if !hasDiskSelection(cfg) {
		if cfg.TimeMachine != nil && cfg.TimeMachine.Enabled {
			return samba.ValidateTimeMachine(cfg, tmPath(cfg))
		}
		return nil
	}
	if err := s.validateAggregate(cfg); err != nil {
		return err
	}
	roots := map[string]bool{}
	for _, remote := range cfg.Remotes {
		roots[strings.ToLower(s.shares.Directory(remote))] = true
	}
	desired := s.remoteDirectories(cfg)
	for _, disk := range cfg.Disks() {
		if !disk.Publish {
			continue
		}
		name, ok := strings.CutPrefix(disk.Directory, "USB-")
		if !ok {
			name, ok = strings.CutPrefix(disk.Directory, "local-")
		}
		if !ok || !diskName.MatchString(name) || roots[strings.ToLower(disk.Directory)] {
			return fmt.Errorf("USB publication path already exists: %s", disk.Directory)
		}
		roots[strings.ToLower(disk.Directory)] = true
		desired[disk.Directory] = true
	}
	// Render the ordinary and ACL shares first to account for Samba's generated
	// names, including suffixes used when ACL share names collide.
	ordinary := strings.ToLower(samba.RenderDisks(cfg, nil, desired))
	used := map[string]bool{}
	for _, disk := range cfg.Disks() {
		p := disk.TimeMachine
		if p == nil || !p.Enabled {
			continue
		}
		name := strings.ToLower(p.Share)
		if used[name] || strings.Contains(ordinary, "\n["+name+"]\n") {
			return errors.New("Time Machine share name is already in use")
		}
		used[name] = true
		projected := *cfg
		projected.TimeMachine = p
		if err := samba.ValidateTimeMachine(&projected, backupPath(cfg, disk.UUID)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) openDiskBindings(ctx context.Context, cfg *config.Config, volumes []timemachine.Volume,
	edits map[string]localDiskEdit, migrating string, grants map[string]backupAccess, keep diskBindings) (diskBindings, map[string]string, error) {
	bindings := diskBindings{}
	status := map[string]string{}
	if !hasDiskSelection(cfg) {
		return bindings, status, nil
	}
	if err := s.validateDiskLayout(cfg); err != nil {
		for _, disk := range cfg.Disks() {
			status[strings.ToLower(disk.UUID)] = err.Error()
		}
		return bindings, status, err
	}
	if volumes == nil {
		var err error
		volumes, err = s.volumeInventory(ctx, cfg)
		if err != nil {
			for _, disk := range cfg.Disks() {
				status[strings.ToLower(disk.UUID)] = err.Error()
			}
			return bindings, status, err
		}
	}
	for _, disk := range cfg.Disks() {
		uuid := strings.ToLower(disk.UUID)
		edit, changed := edits[uuid]
		p := disk.TimeMachine
		backup := p != nil && p.Enabled
		if !disk.Publish && !backup {
			continue
		}
		var ordinaryErr, backupErr error
		if disk.Publish {
			path := filepath.Join(cfg.SMB.SharePath, disk.Directory)
			var target *timemachine.Target
			ordinaryErr = s.checkPublicationPath(path, true)
			if ordinaryErr == nil {
				if previous := keep[path]; previous != nil {
					target, ordinaryErr = previous.ReopenAfterProbeError(volumes, uuid, "")
				}
				if ordinaryErr == nil {
					var volume timemachine.Volume
					volume, ordinaryErr = timemachine.FindDisk(volumes, uuid, true)
					if ordinaryErr == nil {
						target, ordinaryErr = timemachine.OpenTarget(volume, "", nil)
					}
				}
			}
			if target != nil {
				bindings[path] = target
			}
		}
		if backup {
			path := backupPath(cfg, uuid)
			var target *timemachine.Target
			backupErr = s.checkPublicationPath(path, false)
			if backupErr == nil {
				if previous := keep[path]; previous != nil {
					target, backupErr = previous.ReopenAfterProbeError(volumes, uuid, p.Folder)
				}
				if backupErr == nil {
					target, backupErr = s.openBackupTarget(ctx, cfg, disk, volumes, edit.TimeMachine, uuid == migrating, grants)
				}
			}
			if target != nil {
				bindings[path] = target
			}
		}
		if err := errors.Join(ordinaryErr, backupErr); err != nil {
			status[uuid] = err.Error()
			if changed {
				previous := findDisk(s.cfg, uuid)
				if ordinaryErr != nil && (!previous.Publish || edit.renameLegacy) || backupErr != nil && (edit.TimeMachine != nil && edit.TimeMachine.Enabled || !reflect.DeepEqual(previous.TimeMachine, p)) {
					return bindings, status, fmt.Errorf("%s: %w", uuid, err)
				}
			}
		}
	}
	return bindings, status, nil
}

func (s *Server) openBackupTarget(ctx context.Context, cfg *config.Config, disk config.LocalDisk,
	volumes []timemachine.Volume, edit *timeMachineRequest, changeOwner bool, grants map[string]backupAccess) (*timemachine.Target, error) {
	p := disk.TimeMachine
	volume, err := backupVolume(volumes, p)
	if err != nil {
		return nil, err
	}
	if err := samba.CheckAvailable(cfg); err != nil {
		return nil, err
	}
	path := backupPath(cfg, disk.UUID)
	previous := s.tm.bindings[path]
	if edit == nil && previous != nil {
		target, err := timemachine.OpenTarget(volume, p.Folder, nil)
		if err != nil {
			return nil, err
		}
		if target.MountID == previous.MountID && target.Inode == previous.Inode {
			if !p.ReadOnly && volume.Free == 0 {
				return target, errors.New("USB volume has no free space")
			}
			return target, nil
		}
		_ = target.Close()
	}
	if !p.ReadOnly && volume.Free == 0 {
		return nil, errors.New("USB volume has no free space")
	}
	projected := *cfg
	projected.TimeMachine = p
	identity, err := existingTimeMachineIdentity(ctx, &projected)
	if err != nil {
		return nil, err
	}
	var create *timemachine.Identity
	if edit != nil && edit.CreateFolder && p.Folder != "" {
		create = &identity
	}
	target, err := timemachine.OpenTarget(volume, p.Folder, create)
	if err != nil {
		return nil, err
	}
	if changeOwner {
		err = target.CheckOwnershipSupport(identity)
	} else {
		err = target.Probe(ctx, identity, p.ReadOnly)
		if err != nil && edit != nil && edit.Migration != nil && !p.ReadOnly {
			err = errOwnershipRequired
		} else if errors.Is(err, timemachine.ErrDirectoryWrite) && grants != nil && edit != nil && p.SMBUser && !p.ReadOnly {
			grant, grantErr := prepareBackupAccess(target, p, findDisk(s.cfg, disk.UUID).TimeMachine, identity)
			if grantErr == nil {
				grants[path] = grant
				return target, nil
			}
			err = grantErr
		}
	}
	if err != nil {
		removeErr := target.RemoveCreatedFolder()
		_ = target.Close()
		return nil, errors.Join(err, removeErr)
	}
	return target, nil
}

func (s *Server) applyLocalDisks(ctx context.Context, changes []localDiskEdit) (result error) {
	if len(changes) == 0 {
		return nil
	}
	old := s.cfg.Snapshot()
	next := s.cfg.Snapshot()
	next.LocalDisks, next.TimeMachine = next.Disks(), nil
	volumes, inventoryErr := s.volumeInventory(ctx, &old)
	edits := map[string]localDiskEdit{}
	seen := map[string]bool{}
	var migration *timeMachineRequest
	changeOwner := ""
	var physicalDisks []timemachine.USBDisk
	for _, edit := range changes {
		uuid := strings.ToLower(edit.UUID)
		if uuid == "" || seen[uuid] {
			return errors.New("invalid or duplicate USB volume UUID")
		}
		seen[uuid] = true
		if edit.WholeDisk != nil {
			volume, err := timemachine.Find(volumes, uuid)
			if inventoryErr != nil || err != nil || edit.TimeMachine == nil || !edit.TimeMachine.Enabled {
				return errWholeDiskVolume
			}
			if physicalDisks == nil {
				probe, cancel := context.WithTimeout(ctx, 8*time.Second)
				inventory, err := s.formatter.Inventory(probe)
				cancel()
				if err != nil {
					return errors.Join(errWholeDiskVolume, err)
				}
				physicalDisks = inventory.Disks
			}
			if err := validateWholeDiskVolume(physicalDisks, *edit.WholeDisk, volume); err != nil {
				return err
			}
		}
		previous := findDisk(&old, uuid)
		disk := previous
		disk.UUID, disk.Publish = uuid, edit.Publish
		if edit.renameLegacy {
			volume, err := timemachine.FindDisk(volumes, uuid, true)
			if inventoryErr != nil || err != nil {
				continue // Wait for the original volume to reconnect.
			}
			base := strings.TrimPrefix(previous.Directory, "local-")
			if !strings.HasPrefix(base, "USB-") || !diskName.MatchString(base) {
				base = usbPublicationName(volume.Label)
			}
			disk.Directory, err = s.newLocalDirectory(&next, base)
			if err != nil {
				return err
			}
			moveUSBFolderRules(&next, previous.Directory, disk.Directory)
		}
		if edit.formatted != nil {
			volume, err := timemachine.Find(volumes, uuid)
			if err != nil || !edit.formatted.Matches(volume) {
				return errors.New("USB disk or partition changed or is unavailable")
			}
		}
		if disk.Publish && disk.Directory == "" {
			if inventoryErr != nil {
				return inventoryErr
			}
			volume, err := timemachine.FindDisk(volumes, uuid, true)
			if err != nil {
				return err
			}
			disk.Directory, err = s.newLocalDirectory(&next, usbPublicationName(volume.Label))
			if err != nil {
				return err
			}
		}
		if req := edit.TimeMachine; req != nil {
			req.UUID = uuid
			if !req.Enabled {
				if p := disk.TimeMachine; p != nil {
					saved := *p
					saved.Enabled = false
					disk.TimeMachine = &saved
				}
			} else {
				legacyOnly := !previous.Publish && previous.TimeMachine != nil && previous.TimeMachine.Enabled
				if !disk.Publish && !legacyOnly && req.Migration == nil {
					return errors.New("publish the USB disk before enabling Time Machine")
				}
				if _, err := timeMachineAccount(&old, &req.TimeMachine); err != nil {
					return err
				}
				disk.TimeMachine = &req.TimeMachine
			}
			if req.Migration != nil {
				if migration != nil {
					return errors.New("only one manual Time Machine resource can be imported at a time")
				}
				if _, err := s.prepareTimeMachineMigration(ctx, &old, &next, req); err != nil {
					return err
				}
				migration = req
				if req.Migration.ChangeOwner {
					changeOwner = uuid
				}
			}
		}
		if previous.Publish && !disk.Publish && disk.TimeMachine != nil && disk.TimeMachine.Enabled {
			saved := *disk.TimeMachine
			saved.Enabled = false
			disk.TimeMachine = &saved
		}
		if previous.UUID == "" && !disk.Publish && disk.TimeMachine == nil {
			continue
		}
		if reflect.DeepEqual(previous, disk) && (edit.TimeMachine == nil || !edit.TimeMachine.Enabled) {
			continue
		}
		if disk.Publish {
			next.SMB.AggregateDisabled = false
		}
		edits[uuid] = edit
		setDisk(&next, disk)
	}
	if len(edits) == 0 {
		return nil
	}
	for _, disk := range next.LocalDisks {
		if disk.Publish {
			next.SMB.AggregateDisabled = false
		}
	}
	if inventoryErr != nil {
		for uuid := range edits {
			disk, previous := findDisk(&next, uuid), findDisk(&old, uuid)
			if disk.Publish && !previous.Publish || disk.TimeMachine != nil && disk.TimeMachine.Enabled && !reflect.DeepEqual(disk.TimeMachine, previous.TimeMachine) {
				return inventoryErr
			}
		}
		volumes = []timemachine.Volume{}
	}
	grants := map[string]backupAccess{}
	bindings, statuses, err := s.openDiskBindings(ctx, &next, volumes, edits, changeOwner, grants, nil)
	if err != nil {
		bindings.close(true)
		return err
	}
	defer func() {
		if result != nil {
			bindings.close(true)
		}
	}()
	backups, local := s.diskShares(&next, bindings)
	if err := samba.ValidateCandidate(ctx, &next, backups, local); err != nil {
		return err
	}
	if next.SMB.Enabled && !s.tm.paused {
		if err := s.smb.CheckConflicts(ctx, &next, tmEnabled(&next)); err != nil {
			return err
		}
	}
	tx, err := tmTransaction(&old)
	if err != nil {
		return err
	}
	if err := tx.Prepare(); err != nil {
		return err
	}
	wasRunning := s.smb.Running()
	previousBindings := s.tm.bindings
	var stopped, touched, ownerChanged bool
	var permissionsChanged []string
	defer func() {
		if result == nil {
			return
		}
		rollback, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		var rollbackErr error
		if stopped {
			rollbackErr = s.smb.StopInstalled(&next)
		}
		if rollbackErr == nil && ownerChanged {
			rollbackErr = applyTimeMachineOwnership(rollback, &old, bindings[backupPath(&next, changeOwner)], true)
		}
		if rollbackErr == nil {
			rollbackErr = restoreBackupAccess(bindings, grants, permissionsChanged)
		}
		if rollbackErr == nil && touched {
			rollbackErr = errors.Join(s.switchBindings(&old, previousBindings), tx.Restore())
			s.cfg.Replace(old)
		}
		if rollbackErr == nil && stopped && wasRunning {
			rollbackErr = s.smb.StartInstalled(rollback, &old)
		}
		if rollbackErr == nil {
			rollbackErr = tx.Complete()
		}
		if rollbackErr != nil {
			s.tm.recoveryError = rollbackErr.Error()
			result = errors.Join(result, rollbackErr)
		} else {
			_ = os.Remove(tmOwnershipPath(&old))
			_ = os.Remove(backupAccessPath(&old))
		}
		s.updateBonjour(rollback)
	}()
	if err := s.smb.StopInstalled(&old); err != nil {
		return err
	}
	stopped = true
	s.clearBonjour()
	if err := tx.Capture(); err != nil {
		return err
	}
	if err := removeLegacyDiskLinks(next.SMB.SharePath); err != nil {
		return err
	}
	if err := saveBackupAccess(&old, grants); err != nil {
		return err
	}
	for path, grant := range grants {
		projected := next
		projected.TimeMachine = findDisk(&next, grant.UUID).TimeMachine
		identity, err := existingTimeMachineIdentity(ctx, &projected)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if grant.Permissions.UID != identity.UID && grant.Permissions.NewGID != identity.GID {
			return errors.New("SMB account changed before applying backup directory permissions")
		}
		permissionsChanged = append(permissionsChanged, path)
		target := bindings[path]
		if err := target.ApplyDirectoryAccess(grant.Permissions, false); err != nil {
			return err
		}
		if err := target.Probe(ctx, identity, false); err != nil {
			return err
		}
	}
	if changeOwner != "" {
		p := migration.TimeMachine
		projected := next
		projected.TimeMachine = &p
		target := bindings[backupPath(&next, changeOwner)]
		identity, err := existingTimeMachineIdentity(ctx, &projected)
		if err != nil {
			return err
		}
		if err := saveTimeMachineOwnership(ctx, &projected, target, identity, migration.Migration.Bundle); err != nil {
			return err
		}
		ownerChanged = true
		if err := applyTimeMachineOwnership(ctx, &next, target, false); err != nil {
			return err
		}
		if err := target.Probe(ctx, identity, false); err != nil {
			return err
		}
	}
	installed := bindings
	if s.tm.paused || !next.SMB.Enabled {
		installed = nil
	}
	touched = true
	if err := s.switchBindings(&next, installed); err != nil {
		return err
	}
	if err := s.installation(ctx, &next, installed, false); err != nil {
		return err
	}
	for uuid, edit := range edits {
		if edit.TimeMachine == nil || installed[backupPath(&next, uuid)] == nil {
			continue
		}
		projected := next
		profile := *findDisk(&next, uuid).TimeMachine
		projected.TimeMachine = &profile
		password, err := timeMachineAccount(&old, projected.TimeMachine)
		if err != nil {
			return err
		}
		if password != "" && samba.ValidatePassword(password) == nil {
			if err := samba.CheckSMB(ctx, &projected, password); err != nil {
				return err
			}
		}
	}
	if err := s.cfg.Update(func(cfg *config.Config) error {
		cfg.LocalDisks, cfg.TimeMachine, cfg.SMB, cfg.Folders = next.LocalDisks, next.TimeMachine, next.SMB, next.Folders
		return nil
	}); err != nil {
		return err
	}
	if err := syncMigrationConfig(&next); err != nil {
		return err
	}
	if err := tx.Complete(); err != nil {
		return err
	}
	_ = os.Remove(tmOwnershipPath(&old))
	_ = os.Remove(backupAccessPath(&old))
	previousBindings.close(false)
	for _, target := range bindings {
		target.KeepCreatedFolder()
	}
	if installed == nil {
		bindings.close(false)
	}
	s.tm.bindings, s.tm.diskErrors = installed, statuses
	s.updateBonjour(ctx)
	return nil
}

func setDisk(cfg *config.Config, disk config.LocalDisk) {
	for i := range cfg.LocalDisks {
		if strings.EqualFold(cfg.LocalDisks[i].UUID, disk.UUID) {
			cfg.LocalDisks[i] = disk
			return
		}
	}
	cfg.LocalDisks = append(cfg.LocalDisks, disk)
}
