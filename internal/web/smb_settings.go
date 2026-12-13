package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/samba"
)

// This is the editable projection of SMB settings. Runtime paths and user
// credentials are intentionally absent from the patch.
type smbSettings struct {
	ListenIP      string   `json:"listen_ip"`
	BindDevice    string   `json:"bind_device"`
	Workgroup     string   `json:"workgroup"`
	ServerString  string   `json:"server_string"`
	ShareName     string   `json:"share_name"`
	Ports         string   `json:"ports"`
	MinProtocol   string   `json:"min_protocol"`
	MaxProtocol   string   `json:"max_protocol"`
	Enabled       bool     `json:"enabled"`
	GuestOK       bool     `json:"guest_ok"`
	ShareReadOnly bool     `json:"share_readonly"`
	ForceUser     bool     `json:"force_user"`
	ExtraOptions  []string `json:"extra_options"`

	AutoDisableEntwareSamba bool `json:"auto_disable_entware_samba"`
}

func editableSMBSettings(s config.SMB) smbSettings {
	return smbSettings{
		ListenIP: s.ListenIP, BindDevice: s.BindDevice, Workgroup: s.Workgroup,
		ServerString: s.ServerString, ShareName: s.ShareName, Ports: s.Ports,
		MinProtocol: s.MinProtocol, MaxProtocol: s.MaxProtocol, Enabled: s.Enabled,
		GuestOK: s.GuestOK, ShareReadOnly: s.ShareReadOnly, ForceUser: s.ForceUser,
		ExtraOptions: slices.Clone(s.ExtraOptions), AutoDisableEntwareSamba: s.AutoDisableEntwareSamba,
	}
}

func smbSettingsLocks(cfg *config.Config) map[string]string {
	locked := map[string]string{}
	if tmEnabled(cfg) {
		for _, field := range []string{"listen_ip", "bind_device", "ports", "enabled"} {
			locked[field] = "Сначала отключите все назначения Time Machine."
		}
	}
	if samba.AggregateReadOnlyUsesACL(cfg) {
		locked["share_readonly"] = "Запись в общую шару задаётся правилами доступа к корню."
	}
	return locked
}

type smbSettingsError struct {
	Field   string `json:"field,omitempty"`
	Message string `json:"error"`
}

var smbShareName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,62}$`)

var smbProtocolRank = map[string]int{
	"CORE": 1, "COREPLUS": 2, "LANMAN1": 3, "LANMAN2": 4, "NT1": 5,
	"SMB2_02": 6, "SMB2": 7, "SMB2_10": 7, "SMB3_00": 8,
	"SMB3": 10, "SMB3_02": 9, "SMB3_11": 10,
}

func smbPorts(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
}

func prepareSMBSettings(old *config.Config, input smbSettings) (config.Config, *smbSettingsError) {
	next := old.Snapshot()
	previous := editableSMBSettings(old.SMB)
	next.SMB.GuestOK = input.GuestOK
	locks := smbSettingsLocks(&next)
	for _, change := range []struct {
		field   string
		changed bool
	}{
		{"listen_ip", input.ListenIP != previous.ListenIP}, {"bind_device", input.BindDevice != previous.BindDevice},
		{"ports", input.Ports != previous.Ports}, {"enabled", !input.Enabled && previous.Enabled},
		{"share_readonly", input.ShareReadOnly != previous.ShareReadOnly},
	} {
		if message := locks[change.field]; change.changed && message != "" {
			return next, &smbSettingsError{change.field, message}
		}
	}
	if input.ListenIP != previous.ListenIP {
		ip := net.ParseIP(input.ListenIP)
		if ip == nil || ip.To4() == nil || !ip.IsGlobalUnicast() {
			return next, &smbSettingsError{"listen_ip", "Укажите IPv4-адрес SMB в локальной сети."}
		}
	}
	if input.BindDevice != previous.BindDevice {
		if _, err := net.InterfaceByName(input.BindDevice); err != nil {
			return next, &smbSettingsError{"bind_device", "Сетевой интерфейс не найден."}
		}
	}
	if input.Ports != previous.Ports {
		ports := smbPorts(input.Ports)
		if len(ports) == 0 {
			return next, &smbSettingsError{"ports", "Укажите порт SMB."}
		}
		for _, port := range ports {
			if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
				return next, &smbSettingsError{"ports", "Порты SMB задаются числами от 1 до 65535."}
			}
		}
		input.Ports = strings.Join(ports, " ")
	}
	for _, label := range []struct{ field, value, previous string }{
		{"workgroup", input.Workgroup, previous.Workgroup}, {"server_string", input.ServerString, previous.ServerString},
		{"share_name", input.ShareName, previous.ShareName},
	} {
		if label.value == label.previous {
			continue
		}
		if strings.TrimSpace(label.value) == "" || strings.ContainsAny(label.value, "\r\n\x00\\") {
			return next, &smbSettingsError{label.field, "Укажите допустимое имя."}
		}
	}
	if input.ShareName != previous.ShareName && !smbShareName.MatchString(input.ShareName) {
		return next, &smbSettingsError{"share_name", "Укажите допустимое имя шары."}
	}
	if input.MinProtocol != previous.MinProtocol || input.MaxProtocol != previous.MaxProtocol {
		minimum, maximum := smbProtocolRank[input.MinProtocol], smbProtocolRank[input.MaxProtocol]
		if minimum < smbProtocolRank["SMB2_02"] {
			return next, &smbSettingsError{"min_protocol", "Выберите SMB2 или более новую версию."}
		}
		if maximum < minimum {
			return next, &smbSettingsError{"max_protocol", "Максимальный протокол должен быть не ниже минимального."}
		}
	}
	if !slices.Equal(input.ExtraOptions, previous.ExtraOptions) {
		for _, line := range input.ExtraOptions {
			key, _, ok := strings.Cut(line, "=")
			key = strings.Join(strings.Fields(strings.ToLower(key)), " ")
			if !ok || key == "" || strings.HasPrefix(key, "[") || strings.ContainsAny(line, "\r\n\x00\\") ||
				slices.Contains([]string{"include", "config file", "interfaces", "bind interfaces only", "smb ports",
					"workgroup", "server string", "netbios name", "server min protocol", "server max protocol", "min protocol", "max protocol",
					"pid directory", "state directory", "cache directory", "lock directory", "private dir",
					"passdb backend", "security", "server role"}, key) {
				return next, &smbSettingsError{"extra_options", "Недопустимый дополнительный параметр Samba."}
			}
		}
	}
	s := &next.SMB
	s.ListenIP, s.BindDevice, s.Ports = input.ListenIP, input.BindDevice, input.Ports
	s.Workgroup, s.ServerString, s.ShareName = input.Workgroup, input.ServerString, input.ShareName
	s.MinProtocol, s.MaxProtocol = input.MinProtocol, input.MaxProtocol
	s.Enabled, s.GuestOK, s.ShareReadOnly, s.ForceUser = input.Enabled, input.GuestOK, input.ShareReadOnly, input.ForceUser
	s.AutoDisableEntwareSamba = input.AutoDisableEntwareSamba
	s.ExtraOptions = slices.Clone(input.ExtraOptions)
	return next, nil
}

func (s *Server) writeSMBSettings(w http.ResponseWriter) {
	writeJSON(w, map[string]any{
		"settings": editableSMBSettings(s.cfg.SMB), "share_path": s.cfg.SMB.SharePath,
		"locked": smbSettingsLocks(s.cfg), "readonly": s.cfg.Web.ReadOnly, "service": s.smb.Status(),
	})
}

func writeSMBSettingsError(w http.ResponseWriter, status int, detail smbSettingsError) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	writeJSON(w, detail)
}

func (s *Server) handleSMBSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.writeSMBSettings(w)
	case http.MethodPatch:
		old := s.cfg.Snapshot()
		settings := editableSMBSettings(old.SMB)
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&settings); err != nil || decoder.Decode(new(any)) != io.EOF {
			tmError(w, errors.New("Недопустимые настройки SMB."), http.StatusBadRequest)
			return
		}
		next, detail := prepareSMBSettings(&old, settings)
		if detail != nil {
			writeSMBSettingsError(w, http.StatusUnprocessableEntity, *detail)
			return
		}
		previous := old.SMB
		previous.AutoDisableEntwareSamba = next.SMB.AutoDisableEntwareSamba
		if reflect.DeepEqual(previous, next.SMB) {
			if old.SMB.AutoDisableEntwareSamba != next.SMB.AutoDisableEntwareSamba {
				if err := s.cfg.Update(func(cfg *config.Config) error {
					cfg.SMB.AutoDisableEntwareSamba = next.SMB.AutoDisableEntwareSamba
					return nil
				}); err != nil {
					tmError(w, err, http.StatusInternalServerError)
					return
				}
			}
			s.writeSMBSettings(w)
			return
		}
		if err := s.validateDiskLayout(&next); err != nil {
			field := ""
			if strings.Contains(err.Error(), "extra Samba option") {
				field = "extra_options"
			} else if old.SMB.ShareName != next.SMB.ShareName && strings.Contains(err.Error(), "share name") {
				field = "share_name"
			}
			writeSMBSettingsError(w, http.StatusUnprocessableEntity, smbSettingsError{field, err.Error()})
			return
		}
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		if next.SMB.Enabled && !next.SMB.AutoDisableEntwareSamba &&
			(old.SMB.ListenIP != next.SMB.ListenIP || old.SMB.Ports != next.SMB.Ports || old.SMB.BindDevice != next.SMB.BindDevice || !old.SMB.Enabled) {
			if err := s.smb.CheckConflicts(ctx, &next, tmEnabled(&next)); err != nil {
				writeSMBSettingsError(w, http.StatusConflict, smbSettingsError{"listen_ip", err.Error()})
				return
			}
		}
		tx, err := tmTransaction(&old)
		if err != nil {
			tmError(w, err, http.StatusInternalServerError)
			return
		}
		if err := s.applySMBSettings(ctx, &old, &next, tx, s.installSMBSettings); err != nil {
			if !slices.Equal(old.SMB.ExtraOptions, next.SMB.ExtraOptions) && strings.HasPrefix(err.Error(), "testparm:") {
				writeSMBSettingsError(w, http.StatusUnprocessableEntity, smbSettingsError{"extra_options", err.Error()})
				return
			}
			tmError(w, err, http.StatusUnprocessableEntity)
			return
		}
		s.writeSMBSettings(w)
	default:
		w.Header().Set("Allow", "GET, PATCH")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) installSMBSettings(ctx context.Context, cfg *config.Config, bindings diskBindings) error {
	if cfg.SMB.Enabled && !s.tm.paused && cfg.SMB.AutoDisableEntwareSamba {
		if err := s.smb.PrepareStart(ctx, cfg, tmEnabled(cfg)); err != nil {
			return err
		}
	}
	if err := s.installation(ctx, cfg, bindings, false); err != nil {
		return err
	}
	if cfg.SMB.Enabled && !s.tm.paused {
		for _, port := range smbPorts(cfg.SMB.Ports) {
			if err := samba.CheckSMBPort(ctx, cfg.SMB.ListenIP, port); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) applySMBSettings(ctx context.Context, old, next *config.Config, tx *samba.Transaction,
	install func(context.Context, *config.Config, diskBindings) error) (result error) {
	wasRunning, wasPaused := s.smb.Running(), s.tm.paused
	changingDebug := old.SMB.DebugLogging != next.SMB.DebugLogging
	if changingDebug && !wasRunning {
		return s.cfg.Update(func(cfg *config.Config) error {
			cfg.SMB.DebugLogging = next.SMB.DebugLogging
			return nil
		})
	}
	paused := wasPaused && old.SMB.Enabled
	previous, bindings := s.tm.bindings, s.tm.bindings
	statuses := s.tm.diskErrors
	if !next.SMB.Enabled {
		bindings = nil
	} else if !paused && !wasRunning && hasDiskSelection(next) {
		var err error
		bindings, statuses, err = s.openDiskBindings(ctx, next, nil, nil, "", nil, nil)
		if err != nil {
			bindings.close(false)
			return err
		}
		if bindings.same(previous) {
			bindings.close(false)
			bindings = previous
		} else {
			defer func() {
				if result != nil {
					bindings.close(false)
				}
			}()
		}
	}
	backups, local := s.diskShares(next, bindings)
	if err := samba.ValidateSMBSettings(ctx, next, backups, local); err != nil {
		return err
	}

	if changingDebug {
		if count, known := s.smb.SessionCount(ctx); !known || count != 0 {
			return errSMBDebugSessions
		}
	}
	if err := tx.Prepare(); err != nil {
		return err
	}
	var stopped, captured, changedMounts, addedIP bool
	defer func() {
		if result == nil {
			return
		}
		rollback, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		var rollbackErr error
		if captured {
			rollbackErr = s.smb.StopInstalled(next)
			if rollbackErr == nil && changedMounts {
				rollbackErr = s.switchBindings(old, previous)
			}
			if rollbackErr == nil {
				rollbackErr = tx.Restore()
				s.cfg.Replace(*old)
			}
		}
		s.tm.paused = wasPaused
		if rollbackErr == nil && stopped && wasRunning {
			rollbackErr = s.smb.StartInstalled(rollback, old)
		}
		if addedIP {
			rollbackErr = errors.Join(rollbackErr, exec.CommandContext(rollback, "ip", "addr", "del",
				next.SMB.ListenIP+"/32", "dev", next.SMB.BindDevice).Run())
		}
		if rollbackErr == nil {
			rollbackErr = tx.Complete()
		}
		if rollbackErr != nil {
			s.tm.recoveryError = rollbackErr.Error()
			result = errors.Join(result, fmt.Errorf("restore Samba settings: %w", rollbackErr))
		}
		s.updateBonjour(rollback)
	}()
	if err := s.smb.StopInstalled(old); err != nil {
		return err
	}
	stopped = true
	s.clearBonjour()
	if err := tx.Capture(); err != nil {
		return err
	}
	captured = true
	if next.SMB.Enabled && !paused {
		var err error
		addedIP, err = samba.EnsureBindIP(next.SMB)
		if err != nil {
			return err
		}
	}
	if !bindings.same(previous) {
		changedMounts = true
		if err := s.switchBindings(next, bindings); err != nil {
			return err
		}
	}
	s.tm.paused = paused
	if err := install(ctx, next, bindings); err != nil {
		return err
	}
	if err := s.cfg.Update(func(cfg *config.Config) error {
		cfg.SMB, cfg.LocalDisks, cfg.TimeMachine, cfg.Folders = next.SMB, next.LocalDisks, next.TimeMachine, next.Folders
		return nil
	}); err != nil {
		return err
	}
	if err := tx.Complete(); err != nil {
		return err
	}
	if changedMounts {
		previous.close(false)
	}
	s.tm.bindings, s.tm.diskErrors = bindings, statuses
	s.updateBonjour(ctx)
	return nil
}
