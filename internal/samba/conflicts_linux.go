package samba

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
)

const (
	entwareSMBScript = "/opt/etc/init.d/S91smb"
	entwareSMBBackup = "/opt/etc/keenetic-smb-ui"
	entwareSMBConfig = "/opt/etc/samba/smb.conf"
	entwareSMBPID    = "/opt/var/run/samba/smbd.pid"
	entwareSMBBinary = "/opt/sbin/smbd"
	entwareSMBLabel  = "Entware Samba"
)

type smbSocket struct {
	ip           netip.Addr
	port         uint16
	inode, state string
	owners       []smbProcess
}

type smbProcess struct {
	pid                      int
	exe, args, start, parent string
}

type entwareSMBState struct {
	report  SMBConflicts
	process smbProcess
	script  fsIdentity
}

type fsIdentity struct {
	mode          os.FileMode
	device, inode uint64
}

func readSMBSockets(reader io.Reader, endpoint smbEndpoint) ([]smbSocket, error) {
	scanner := bufio.NewScanner(reader)
	if !scanner.Scan() {
		return nil, errors.New(errInspectSMB)
	}
	var sockets []smbSocket
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 10 {
			return nil, errors.New(errInspectSMB)
		}
		host, portText, ok := strings.Cut(fields[1], ":")
		port, err := strconv.ParseUint(portText, 16, 16)
		if !ok || err != nil {
			return nil, errors.New(errInspectSMB)
		}
		if fields[3] == "0A" && !endpoint.ports[uint16(port)] || fields[9] == "0" && fields[3] != "0A" {
			continue
		}
		raw, err := hex.DecodeString(host)
		if err != nil || (len(raw) != 4 && len(raw) != 16) {
			return nil, errors.New(errInspectSMB)
		}
		for i := 0; i < len(raw); i += 4 {
			binary.BigEndian.PutUint32(raw[i:], binary.NativeEndian.Uint32(raw[i:]))
		}
		ip, _ := netip.AddrFromSlice(raw)
		sockets = append(sockets, smbSocket{ip: ip, port: uint16(port), inode: fields[9], state: fields[3]})
	}
	return sockets, scanner.Err()
}

func readSMBProcess(pid int) smbProcess {
	dir := fmt.Sprintf("/proc/%d", pid)
	exe, _ := os.Readlink(dir + "/exe")
	args, _ := os.ReadFile(dir + "/cmdline")
	stat, _ := os.ReadFile(dir + "/stat")
	_, tail, _ := strings.Cut(string(stat), ") ")
	fields := strings.Fields(tail)
	if len(fields) < 20 || fields[0] == "Z" {
		return smbProcess{}
	}
	return smbProcess{pid, exe, string(args), fields[19], fields[1]}
}

func readSMBPID(path string) int {
	raw, _ := os.ReadFile(path)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	return pid
}

func readSMBListeningState(ctx context.Context, endpoint smbEndpoint) ([]smbSocket, error) {
	var sockets []smbSocket
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		file, err := os.Open(path)
		if path == "/proc/net/tcp6" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		items, err := readSMBSockets(file, endpoint)
		file.Close()
		if err != nil {
			return nil, err
		}
		sockets = append(sockets, items...)
	}
	byInode := make(map[string]int)
	for i, socket := range sockets {
		byInode["socket:["+socket.inode+"]"] = i
	}
	if len(byInode) == 0 {
		return sockets, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		dir := "/proc/" + entry.Name() + "/fd/"
		fds, _ := os.ReadDir(dir)
		var process smbProcess
		for _, fd := range fds {
			link, _ := os.Readlink(dir + fd.Name())
			i, ok := byInode[link]
			if !ok {
				continue
			}
			if process.pid == 0 {
				process = readSMBProcess(pid)
			}
			if process.pid != 0 && !slices.Contains(sockets[i].owners, process) {
				sockets[i].owners = append(sockets[i].owners, process)
			}
		}
	}
	return sockets, nil
}

func isEntwareSMB(process, master smbProcess) bool {
	if master.pid <= 1 || master.exe != entwareSMBBinary ||
		(master.args != "smbd\x00-D\x00" && master.args != entwareSMBBinary+"\x00-D\x00") {
		return false
	}
	return process == master || (process.exe == entwareSMBBinary && process.parent == strconv.Itoa(master.pid))
}

func socketSMBOwner(socket smbSocket, managed, entware smbProcess, cfg *config.Config) string {
	if len(socket.owners) == 0 {
		return "Unknown service"
	}
	owner := ""
	for _, process := range socket.owners {
		kind := filepath.Base(process.exe)
		switch {
		case managed.pid > 1 && (process == managed || process.parent == strconv.Itoa(managed.pid)) &&
			managedProcess(process.exe, []byte(process.args), cfg.Paths.SambaConf):
			kind = "Keenetic SMB"
		case isEntwareSMB(process, entware):
			kind = entwareSMBLabel
		case kind == "" || kind == "." || kind == "Keenetic SMB" || kind == entwareSMBLabel:
			kind = "Unknown service"
		}
		if owner != "" && owner != kind {
			return "Multiple services"
		}
		owner = kind
	}
	return owner
}

func hasEntwareSMBClient(socket smbSocket, endpoint smbEndpoint, entware smbProcess) bool {
	return socket.state != "0A" && (slices.ContainsFunc(socket.owners, func(p smbProcess) bool {
		return isEntwareSMB(p, entware)
	}) || (endpoint.overlaps(socket.ip, socket.port) || socket.port == 139 || socket.port == 445) && len(socket.owners) == 0)
}

func smbFileIdentity(info os.FileInfo) fsIdentity {
	stat := info.Sys().(*syscall.Stat_t)
	return fsIdentity{info.Mode(), uint64(stat.Dev), uint64(stat.Ino)}
}

func trustedSMBFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0022 == 0 && info.Sys().(*syscall.Stat_t).Uid == 0
}

func inspectSMBConflicts(ctx context.Context, cfg *config.Config, endpoint smbEndpoint) (SMBConflicts, error) {
	state, err := inspectEntwareSMB(ctx, cfg, endpoint)
	return state.report, err
}

func inspectEntwareSMB(ctx context.Context, cfg *config.Config, endpoint smbEndpoint) (entwareSMBState, error) {
	var state entwareSMBState
	sockets, err := readSMBListeningState(ctx, endpoint)
	if err != nil {
		return state, fmt.Errorf("%s: %w", errInspectSMB, err)
	}
	managed := readSMBProcess(readSMBPID(filepath.Join(cfg.Paths.SambaPidDir, "smbd.pid")))
	entware := readSMBProcess(readSMBPID(entwareSMBPID))
	external, active := false, false
	entwareConflict := false
	for _, socket := range sockets {
		if socket.state == "0A" {
			if !endpoint.overlaps(socket.ip, socket.port) {
				continue
			}
			owner := socketSMBOwner(socket, managed, entware, cfg)
			if owner == "Keenetic SMB" {
				continue
			}
			state.report.Listeners = append(state.report.Listeners, SMBListener{socket.ip.String(), socket.port, owner})
			entwareConflict = entwareConflict || owner == entwareSMBLabel
			external = external || owner != entwareSMBLabel
		} else if hasEntwareSMBClient(socket, endpoint, entware) {
			active = true
		}
	}

	info, err := os.Lstat(entwareSMBScript)
	configInfo, configErr := os.Stat(entwareSMBConfig)
	if err != nil && !errors.Is(err, os.ErrNotExist) || configErr != nil && !errors.Is(configErr, os.ErrNotExist) {
		return state, errors.New(errInspectSMB)
	}
	if errors.Is(configErr, os.ErrNotExist) || (!entwareConflict && info == nil) {
		return state, nil
	}
	if info != nil {
		state.script = smbFileIdentity(info)
	}
	state.process = entware
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	testparm := "/opt/bin/testparm"
	output, testErr := exec.CommandContext(probe, testparm, "-s", "-v", entwareSMBConfig).Output()
	if errors.Is(testErr, os.ErrNotExist) {
		testparm = "/opt/sbin/testparm"
		output, testErr = exec.CommandContext(probe, testparm, "-s", "-v", entwareSMBConfig).Output()
	}
	raw, rawErr := os.ReadFile(entwareSMBConfig)
	packageFiles, _ := os.ReadFile("/opt/lib/opkg/info/samba4-server.list")
	effective := parseEntwareSMBConfig(string(output))
	if testErr == nil && effective.options != nil && effective.options["smb ports"] == "" {
		ports, err := exec.CommandContext(probe, testparm, "-s", "--parameter-name=smb ports", entwareSMBConfig).Output()
		if err == nil {
			effective.options["smb ports"] = strings.TrimSpace(string(ports))
		}
	}
	configKnown := testErr == nil && rawErr == nil && effective.options != nil && !externalEntwareSMBConfig(string(raw))
	// Keenetic can pass init scripts to a shell even without the executable bit.
	state.report.Autostart = info != nil && (!configKnown || effective.mayOverlap(endpoint))
	if !entwareConflict && !state.report.Autostart {
		return state, nil
	}
	if entware.pid > 1 && !isEntwareSMB(entware, entware) {
		external = true
	}
	// A running peer must be tied to the default pidfile, even when the
	// conflict is currently only an autostart risk.
	for _, socket := range sockets {
		if slices.ContainsFunc(socket.owners, func(p smbProcess) bool {
			return p.exe == entwareSMBBinary && p.args == "smbd\x00-D\x00" && !isEntwareSMB(p, entware)
		}) {
			external = true
		}
	}
	switch {
	case external:
		state.report.Reason = "An unidentified or separate SMB service requires manual configuration"
	case info == nil || !trustedSMBFile(info) || !trustedSMBFile(configInfo) ||
		!slices.Contains(strings.Fields(string(packageFiles)), entwareSMBScript) || !configKnown:
		state.report.Reason = "Cannot verify that Entware Samba uses the standard configuration"
	case active:
		state.report.Reason = "Entware Samba has active clients"
	case effective.shared():
		state.report.Reason = "Entware Samba has configured shares"
	default:
		id := sha256.Sum256([]byte(fmt.Sprintf("%v|%v|%v|%s|%s|%s|%v|%v", state.script, state.process,
			smbFileIdentity(configInfo), raw, output, endpoint.ip, endpoint.ports, state.report.Listeners)))
		state.report.ID = hex.EncodeToString(id[:])
	}
	return state, nil
}

type entwareSMBConfigView struct {
	options map[string]string
	shares  bool
}

func externalEntwareSMBConfig(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		key, _, ok := strings.Cut(line, "=")
		if key = strings.ToLower(strings.TrimSpace(key)); ok && (key == "include" || key == "config file") {
			return true
		}
	}
	return false
}

func parseEntwareSMBConfig(text string) entwareSMBConfigView {
	var config entwareSMBConfigView
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if !strings.EqualFold(line, "[global]") {
				config.shares = true
				break
			}
			config.options = make(map[string]string)
		} else if key, value, ok := strings.Cut(line, "="); ok && config.options != nil {
			config.options[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
		}
	}
	return config
}

func (c entwareSMBConfigView) shared() bool {
	return c.shares || c.options["usershare max shares"] != "0" ||
		!strings.EqualFold(c.options["registry shares"], "no") ||
		!strings.EqualFold(c.options["config backend"], "file")
}

func (c entwareSMBConfigView) mayOverlap(endpoint smbEndpoint) bool {
	fields := strings.Fields(strings.ReplaceAll(c.options["smb ports"], ",", " "))
	if len(fields) != 0 && !slices.ContainsFunc(fields, func(field string) bool {
		switch field {
		case "tcp":
			return endpoint.ports[445]
		case "nbt":
			return endpoint.ports[139]
		}
		field = strings.TrimPrefix(strings.TrimPrefix(field, "tcp:"), "nbt:")
		port, err := strconv.ParseUint(field, 10, 16)
		return err != nil || endpoint.ports[uint16(port)]
	}) {
		return false
	}
	if !strings.EqualFold(c.options["bind interfaces only"], "yes") {
		return true
	}
	addresses := strings.Fields(strings.ReplaceAll(c.options["interfaces"], ",", " "))
	return len(addresses) == 0 || slices.ContainsFunc(addresses, func(value string) bool {
		ip, err := netip.ParseAddr(strings.TrimSuffix(value, "/32"))
		return err != nil || ip.Unmap() == endpoint.ip || ip.IsUnspecified()
	})
}

func resolveSMBConflicts(ctx context.Context, cfg *config.Config, endpoint smbEndpoint, id string) error {
	state, err := inspectEntwareSMB(ctx, cfg, endpoint)
	if err != nil {
		return err
	}
	if id == "" || id != state.report.ID {
		return errors.New("Samba conflict changed. Check again")
	}
	return disableEntwareSMBAutostart(entwareSMBScript, entwareSMBBackup, state.script, func() error {
		if state.process.pid == 0 {
			return nil
		}
		return stopEntwareSMB(ctx, endpoint, state.process)
	})
}

func disableEntwareSMBAutostart(script, backupRoot string, expected fsIdentity, stop func() error) error {
	fd, err := syscall.Open(script, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), script)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || smbFileIdentity(info) != expected {
		return errors.New("Samba conflict changed. Check again")
	}
	dir, err := os.MkdirTemp(backupRoot, "entware-samba-disabled-")
	if err != nil {
		return err
	}
	defer os.Remove(dir) // Keep directories that contain a saved script.
	saved := filepath.Join(dir, filepath.Base(script))
	if err := os.Rename(script, saved); err != nil {
		return err
	}
	restore := func(cause error) error {
		// Linking restores the original inode without replacing a new package script.
		if err := os.Link(saved, script); err != nil {
			return errors.Join(cause, fmt.Errorf("cannot restore Entware Samba startup script, saved at %s: %w", saved, err))
		}
		return errors.Join(cause, os.Remove(saved))
	}
	moved, err := os.Lstat(saved)
	if err != nil || smbFileIdentity(moved) != expected {
		return restore(errors.New("Samba conflict changed. Check again"))
	}
	if err := stop(); err != nil {
		return restore(err)
	}
	log.Printf("Saved standalone Entware Samba startup script at %s", saved)
	return nil
}

func stopEntwareSMB(ctx context.Context, endpoint smbEndpoint, master smbProcess) error {
	sockets, err := readSMBListeningState(ctx, endpoint)
	if err != nil {
		return err
	}
	for _, socket := range sockets {
		if hasEntwareSMBClient(socket, endpoint, master) {
			return errors.New("Entware Samba has active clients")
		}
	}
	process, err := os.FindProcess(master.pid)
	if err != nil {
		return err
	}
	defer process.Release()
	if readSMBProcess(master.pid) != master {
		return errors.New("Samba conflict changed. Check again")
	}
	if err := process.Signal(syscall.SIGTERM); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for readSMBProcess(master.pid).start == master.start {
		select {
		case <-ctx.Done():
			return errors.New("Entware Samba did not stop")
		case <-ticker.C:
		}
	}
	return nil
}
