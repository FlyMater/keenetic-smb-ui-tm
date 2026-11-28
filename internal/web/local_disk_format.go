package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/ndms"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/samba"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

type diskFormatRequest struct {
	timemachine.FormatTarget
	TimeMachine  timeMachineRequest `json:"time_machine"`
	Confirmation string             `json:"confirmation,omitempty"`
}

type diskFormatConfirmation struct {
	operation    uint64
	expires      time.Time
	request      diskFormatRequest
	plan         timemachine.FormatPlan
	publications []string
}

type diskFormatResponse struct {
	Status   string `json:"status"`
	Stage    string `json:"stage"`
	UUID     string `json:"uuid,omitempty"`
	Error    string `json:"error,omitempty"`
	Finished int64  `json:"finished_at,omitempty"`
}

type diskFormatStatus struct {
	diskFormatResponse
	ID        uint64              `json:"id"`
	Disk      string              `json:"disk"`
	Partition string              `json:"partition,omitempty"`
	Started   int64               `json:"started_at"`
	Writing   bool                `json:"writing"`
	Profile   *config.TimeMachine `json:"profile,omitempty"`
	result    timemachine.FormatResult
	request   timeMachineRequest
	retired   []string
}

// Read-only progress has its own lock so it stays available during a format.
func (s *Server) handleDiskFormatStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuthentication(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.formatStatusMu.Lock()
	status := s.formatStatus
	s.formatStatusMu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status)
}

func (s *Server) startDiskFormatStatus(target timemachine.FormatTarget, id uint64) uint64 {
	s.formatStatusMu.Lock()
	defer s.formatStatusMu.Unlock()
	if id == 0 {
		s.formatSequence++
		id = s.formatSequence
	}
	s.formatStatus = diskFormatStatus{
		ID: id, Disk: target.Disk, Partition: target.Partition, Started: time.Now().UnixMilli(),
		diskFormatResponse: diskFormatResponse{Status: "running", Stage: "checking"},
	}
	return id
}

func (s *Server) markFormattedDiskPublished(edits []localDiskEdit) {
	s.formatStatusMu.Lock()
	defer s.formatStatusMu.Unlock()
	status := &s.formatStatus
	if status.Status != "formatted" || status.UUID == "" {
		return
	}
	for _, edit := range edits {
		if strings.EqualFold(edit.UUID, status.UUID) && edit.TimeMachine != nil && edit.TimeMachine.Enabled &&
			s.tm.bindings[backupPath(s.cfg, edit.UUID)] != nil {
			status.Status, status.Stage, status.Error = "applied", "complete", ""
			status.Profile = nil
			status.result, status.request = timemachine.FormatResult{}, timeMachineRequest{}
			status.Finished = time.Now().UnixMilli()
			break
		}
	}
}

var errFormatConfirmation = errors.New("USB format confirmation expired or the selection changed")

func (s *Server) handleDiskFormat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var request diskFormatRequest
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
	decoder.DisallowUnknownFields()
	if media != "application/json" || decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
		tmError(w, errors.New("Invalid USB format request"), http.StatusBadRequest)
		return
	}
	token := request.Confirmation
	request.Confirmation = ""
	submitted := request
	confirmed, err := s.takeFormatConfirmation(token, request, time.Now())
	if err != nil {
		tmError(w, err, http.StatusConflict)
		return
	}
	id := s.startDiskFormatStatus(request.FormatTarget, confirmed.operation)
	progress := func(stage string, writing bool) {
		s.formatStatusMu.Lock()
		s.formatStatus.Stage = stage
		s.formatStatus.Writing = s.formatStatus.Writing || writing
		s.formatStatusMu.Unlock()
	}
	finish := func(response diskFormatResponse) diskFormatResponse {
		s.formatStatusMu.Lock()
		if response.Stage == "" {
			response.Stage = s.formatStatus.Stage
		}
		response.Finished = time.Now().UnixMilli()
		s.formatStatus.diskFormatResponse = response
		if response.Status == "formatted" && response.UUID != "" {
			profile := request.TimeMachine.TimeMachine
			s.formatStatus.Profile = &profile
		} else {
			s.formatStatus.result, s.formatStatus.request = timemachine.FormatResult{}, timeMachineRequest{}
			s.formatStatus.retired = nil
		}
		s.formatStatusMu.Unlock()
		return response
	}
	fail := func(err error, status int) {
		finish(diskFormatResponse{Status: "not_started", Error: err.Error()})
		tmError(w, err, status)
	}
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Minute)
	defer cancel()
	preflight, stop := context.WithTimeout(ctx, 30*time.Second)
	cfg := s.cfg.Snapshot()
	guard, plan, edits, publications, err := s.prepareDiskFormat(preflight, &cfg, &request)
	stop()
	if err != nil {
		fail(err, http.StatusUnprocessableEntity)
		return
	}
	if token == "" {
		token, err := s.rememberFormatConfirmation(submitted, plan, publications, time.Now(), id)
		if err != nil {
			fail(err, http.StatusServiceUnavailable)
			return
		}
		finish(diskFormatResponse{Status: "awaiting_confirmation", Stage: "confirmation"})
		writeJSON(w, map[string]any{"id": id, "confirmation": token, "disk": plan.Disk,
			"devices": plan.Devices, "format": request.Format, "publications": publications})
		return
	}
	if !confirmed.plan.SameConfirmation(plan) || !slices.Equal(confirmed.publications, publications) {
		fail(errFormatConfirmation, http.StatusConflict)
		return
	}
	response, err := s.executeDiskFormat(ctx, request, guard, plan, edits, progress)
	if err != nil {
		fail(err, http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, finish(response))
}

func (s *Server) handleResumeDiskFormat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var request struct {
		ID uint64 `json:"id"`
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if media != "application/json" || decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || request.ID == 0 {
		tmError(w, errors.New("Invalid USB format request"), http.StatusBadRequest)
		return
	}
	s.formatStatusMu.Lock()
	status := s.formatStatus
	if status.ID != request.ID || status.Status != "formatted" || status.result.UUID == "" {
		s.formatStatusMu.Unlock()
		tmError(w, errors.New("There is no formatted USB volume to resume"), http.StatusConflict)
		return
	}
	s.formatStatus.Status, s.formatStatus.Error, s.formatStatus.Finished = "running", "", 0
	s.formatStatusMu.Unlock()
	ctx, cancel := context.WithTimeout(s.ctx, 90*time.Second)
	defer cancel()
	response := s.publishFormattedVolume(ctx, status.result, status.request, status.retired, func(stage string, _ bool) {
		s.formatStatusMu.Lock()
		s.formatStatus.Stage = stage
		s.formatStatusMu.Unlock()
	})
	s.formatStatusMu.Lock()
	response.Finished = time.Now().UnixMilli()
	s.formatStatus.diskFormatResponse = response
	if response.Status == "applied" {
		s.formatStatus.Profile = nil
		s.formatStatus.result, s.formatStatus.request = timemachine.FormatResult{}, timeMachineRequest{}
		s.formatStatus.retired = nil
	}
	s.formatStatusMu.Unlock()
	writeJSON(w, response)
}

func (s *Server) rememberFormatConfirmation(request diskFormatRequest, plan timemachine.FormatPlan,
	publications []string, now time.Time, id uint64) (string, error) {
	if s.formatConfirmations == nil {
		s.formatConfirmations = make(map[string]diskFormatConfirmation)
	}
	for token, session := range s.formatConfirmations {
		if !now.Before(session.expires) {
			delete(s.formatConfirmations, token)
		}
	}
	if len(s.formatConfirmations) >= 32 {
		return "", errors.New("Too many pending USB format confirmations")
	}
	var random [24]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(random[:])
	s.formatConfirmations[token] = diskFormatConfirmation{id, now.Add(3 * time.Minute), request, plan, publications}
	return token, nil
}

func (s *Server) takeFormatConfirmation(token string, request diskFormatRequest, now time.Time) (diskFormatConfirmation, error) {
	if token == "" {
		return diskFormatConfirmation{}, nil
	}
	confirmed, ok := s.formatConfirmations[token]
	delete(s.formatConfirmations, token)
	if !ok || !now.Before(confirmed.expires) || confirmed.request != request {
		return diskFormatConfirmation{}, errFormatConfirmation
	}
	return confirmed, nil
}

func (s *Server) prepareDiskFormat(ctx context.Context, cfg *config.Config, request *diskFormatRequest) (
	timemachine.FormatProtection, timemachine.FormatPlan, []localDiskEdit, []string, error) {
	var guard timemachine.FormatProtection
	var plan timemachine.FormatPlan
	profile := &request.TimeMachine
	if request.Disk == "" || len(request.DiskID) != 64 || (request.Partition == "") != (request.PartitionID == "") ||
		request.Partition != "" && len(request.PartitionID) != 64 ||
		!profile.Enabled || profile.UUID != "" || profile.ReadOnly || profile.Migration != nil {
		return guard, plan, nil, nil, errors.New("Invalid USB format request")
	}
	if s.tm.paused {
		return guard, plan, nil, nil, errors.New("Start managed Samba before formatting a Time Machine disk")
	}
	if err := s.smb.CheckConflicts(ctx, cfg, true); err != nil {
		return guard, plan, nil, nil, err
	}
	if parts, err := timemachine.FolderParts(profile.Folder); err != nil || len(parts) > 1 {
		return guard, plan, nil, nil, errors.New("Choose a single top-level folder for the new Time Machine volume")
	}
	profile.CreateFolder = profile.Folder != ""
	projected := cfg.Snapshot()
	projected.TimeMachine = &profile.TimeMachine
	if _, err := timeMachineAccount(cfg, &profile.TimeMachine); err != nil {
		return guard, plan, nil, nil, err
	}
	if !profile.SMBUser {
		return guard, plan, nil, nil, errors.New("Choose an enabled SMB account with write access")
	}
	if err := samba.ValidateTimeMachine(&projected, backupPath(cfg, "new-usb-volume")); err != nil {
		return guard, plan, nil, nil, err
	}
	if _, err := existingTimeMachineIdentity(ctx, &projected); err != nil {
		return guard, plan, nil, nil, err
	}
	if err := samba.CheckAvailable(cfg); err != nil {
		return guard, plan, nil, nil, err
	}
	if cfg.TimeMachine != nil && cfg.TimeMachine.Enabled && cfg.TimeMachine.UUID == "" {
		return guard, plan, nil, nil, errors.New("Cannot verify the existing Time Machine target")
	}
	guard = timemachine.FormatProtection{
		Paths: []string{cfg.Paths.ConfigFile, cfg.Paths.DataDir, cfg.Paths.SambaConf, cfg.Paths.SambaPidDir,
			cfg.SMB.SharePath, samba.PassDB, "/opt"},
		ManagedMounts: slices.Clone(s.tm.mounts),
	}
	manual, _, err := s.legacyTimeMachine(ctx, cfg)
	if err != nil {
		return guard, plan, nil, nil, err
	}
	if manual != nil {
		guard.BackupUUIDs = append(guard.BackupUUIDs, manual.Profile.UUID)
	}
	for _, disk := range cfg.Disks() {
		if disk.TimeMachine != nil && disk.TimeMachine.Enabled {
			guard.BackupUUIDs = append(guard.BackupUUIDs, disk.UUID)
		}
	}
	plan, err = s.formatter.Prepare(ctx, request.FormatTarget, guard)
	if err != nil {
		return guard, plan, nil, nil, err
	}
	size := plan.Disk.Size
	if request.Partition != "" {
		if len(plan.Devices) != 1 {
			return guard, plan, nil, nil, errFormatConfirmation
		}
		size = plan.Devices[0].Size
	}
	if profile.LimitGiB > size>>30 {
		return guard, plan, nil, nil, errors.New("backup limit exceeds USB volume capacity")
	}

	// Validate the future share layout with the same rules as a normal disk
	// edit. The real volume UUID becomes available only after mkfs.
	projected = cfg.Snapshot()
	projected.LocalDisks, projected.TimeMachine = projected.Disks(), nil
	var edits []localDiskEdit
	var publications []string
	for _, device := range plan.Devices {
		disk := findDisk(cfg, device.UUID)
		if device.UUID == "" || !disk.Publish {
			continue
		}
		edits = append(edits, localDiskEdit{UUID: disk.UUID})
		publications = append(publications, cfg.SMB.ShareName+"/"+disk.Directory)
		disk.Publish = false
		setDisk(&projected, disk)
	}
	projected.LocalDisks = append(projected.LocalDisks, config.LocalDisk{
		UUID: "new-usb-volume", Directory: "local-new-usb-volume", Publish: true, TimeMachine: &profile.TimeMachine,
	})
	if err := s.validateDiskLayout(&projected); err != nil {
		return guard, plan, nil, nil, err
	}
	return guard, plan, edits, publications, nil
}

func (s *Server) executeDiskFormat(ctx context.Context, request diskFormatRequest, guard timemachine.FormatProtection,
	plan timemachine.FormatPlan, edits []localDiskEdit, progress timemachine.FormatProgress) (diskFormatResponse, error) {
	var response diskFormatResponse
	if len(edits) != 0 {
		progress("withdrawing", false)
	}
	if err := s.applyLocalDisks(ctx, edits); err != nil {
		return response, err
	}
	var attemptedUnmount []string
	var restoreManaged func(context.Context) error
	restore := func(cause error) error {
		cleanup, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		for _, uuid := range attemptedUnmount {
			cause = errors.Join(cause, ndms.SetUSBMount(cleanup, uuid, true))
		}
		if restoreManaged != nil {
			cause = errors.Join(cause, restoreManaged(cleanup))
		}
		for i := range edits {
			edits[i].Publish = true
		}
		return errors.Join(cause, s.applyLocalDisks(cleanup, edits))
	}
	if len(edits) != 0 {
		progress("checking", false)
		recheck := guard
		recheck.ManagedMounts = slices.Clone(s.tm.mounts)
		fresh, err := s.formatter.Prepare(ctx, request.FormatTarget, recheck)
		if err != nil || !plan.SameTarget(fresh) || !slices.Equal(plan.MountedUUID, fresh.MountedUUID) {
			return response, restore(errors.Join(errFormatConfirmation, err))
		}
		guard = recheck
	}
	for _, uuid := range plan.MountedUUID {
		progress("unmounting", false)
		attemptedUnmount = append(attemptedUnmount, uuid)
		if err := ndms.SetUSBMount(ctx, uuid, false); err != nil {
			return response, restore(err)
		}
	}
	restoreManaged, err := plan.DetachFormattedMounts()
	if err != nil {
		return response, restore(err)
	}

	begun := false
	result, err := s.formatter.Format(ctx, request.FormatTarget, guard, plan, func(stage string, writing bool) {
		begun = begun || writing
		progress(stage, begun)
	})
	if err != nil {
		if !begun {
			return response, restore(err)
		}
		return diskFormatResponse{Status: "interrupted", Stage: result.Stage, Error: err.Error()}, nil
	}
	retired := retiredFormatUUIDs(s.cfg, plan.Devices, result.UUID)
	s.formatStatusMu.Lock()
	s.formatStatus.result, s.formatStatus.request = result, request.TimeMachine
	s.formatStatus.retired = retired
	s.formatStatusMu.Unlock()
	return s.publishFormattedVolume(ctx, result, request.TimeMachine, retired, progress), nil
}

func retiredFormatUUIDs(cfg *config.Config, devices []timemachine.USBDevice, newUUID string) []string {
	var retired []string
	for _, device := range devices {
		uuid := strings.ToLower(device.UUID)
		if uuid != "" && !strings.EqualFold(uuid, newUUID) && !slices.Contains(retired, uuid) && findDisk(cfg, uuid).UUID != "" {
			retired = append(retired, uuid)
		}
	}
	return retired
}

func (s *Server) publishFormattedVolume(ctx context.Context, result timemachine.FormatResult, profile timeMachineRequest,
	retired []string, progress timemachine.FormatProgress) diskFormatResponse {
	response := diskFormatResponse{Status: "formatted", Stage: "mounting", UUID: result.UUID}
	if len(retired) != 0 {
		response.Stage = "cleaning"
		progress(response.Stage, true)
		if err := result.VerifyFormattedVolume(ctx); err != nil {
			response.Error = err.Error()
			return response
		}
		if err := s.forgetSavedDisks(ctx, retired); err != nil {
			response.Error = errors.Join(errors.New("Could not remove saved settings for the previous USB volumes"), err).Error()
			return response
		}
		s.formatStatusMu.Lock()
		s.formatStatus.retired = nil
		s.formatStatusMu.Unlock()
		response.Stage = "mounting"
	}
	progress(response.Stage, true)
	if err := s.awaitFormattedVolume(ctx, result); err != nil {
		response.Error = err.Error()
		return response
	}
	if err := result.VerifyFormattedVolume(ctx); err != nil {
		response.Error = err.Error()
		return response
	}
	response.Stage = "publishing"
	progress(response.Stage, true)
	if err := s.applyLocalDisks(ctx, []localDiskEdit{{UUID: result.UUID, Publish: true,
		TimeMachine: &profile, formatted: &result}}); err != nil {
		response.Error = err.Error()
		return response
	}
	response.Status, response.Stage = "applied", "complete"
	return response
}

func (s *Server) awaitFormattedVolume(ctx context.Context, result timemachine.FormatResult) error {
	if err := result.VerifyFormattedVolume(ctx); err != nil {
		return err
	}
	check := func(ctx context.Context) (bool, error) {
		volumes, err := s.volumeInventory(ctx, s.cfg)
		if err != nil {
			return false, err
		}
		for _, volume := range volumes {
			if !strings.EqualFold(volume.UUID, result.UUID) {
				continue
			}
			if volume.Reason != "" {
				return false, errors.New(volume.Reason)
			}
			if !result.Matches(volume) {
				return false, errors.New("USB disk or partition changed or is unavailable")
			}
			return true, nil
		}
		return false, nil
	}
	native, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return waitForFormattedMount(ctx, native, check, func() {
		_ = result.NotifyMountManager()
	}, func(ctx context.Context) {
		_ = ndms.SetUSBMount(ctx, result.UUID, true)
	}, result.MountFormattedVolume)
}

func waitForFormattedMount(ctx, native context.Context, check func(context.Context) (bool, error),
	notify func(), mountNative func(context.Context), fallback func(context.Context) error) error {
	if mounted, err := check(ctx); mounted || err != nil {
		return err
	}
	notify()
	for native.Err() == nil {
		mountNative(native)
		if mounted, err := check(ctx); mounted || err != nil {
			return err
		}
		select {
		case <-native.Done():
		case <-time.After(2 * time.Second):
		}
	}
	if mounted, err := check(ctx); mounted || err != nil {
		return err
	}
	mountErr := fallback(ctx)
	if mounted, err := check(ctx); mounted || err != nil {
		return err
	}
	return errors.Join(errors.New("The formatted volume has not mounted"), mountErr)
}
