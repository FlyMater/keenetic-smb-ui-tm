package samba

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
)

const (
	errInspectSMB       = "Cannot verify Samba port ownership"
	ErrEntwareAutostart = "Entware Samba can take this port at startup"
)

type SMBListener struct {
	Address string `json:"address"`
	Port    uint16 `json:"port"`
	Owner   string `json:"owner"`
}

type SMBConflicts struct {
	Listeners []SMBListener `json:"listeners,omitempty"`
	Autostart bool          `json:"autostart"`
	ID        string        `json:"id,omitempty"`
	Reason    string        `json:"reason,omitempty"`
}

type smbEndpoint struct {
	ip    netip.Addr
	ports map[uint16]bool
}

func configuredSMBEndpoint(cfg *config.Config, timeMachine bool) (smbEndpoint, error) {
	ip, err := netip.ParseAddr(cfg.SMB.ListenIP)
	if err != nil || !ip.Is4() || ip.IsUnspecified() {
		return smbEndpoint{}, errors.New("Invalid Samba listen IP")
	}
	ports := make(map[uint16]bool)
	value := orDefault(cfg.SMB.Ports, "445")
	for _, field := range strings.FieldsFunc(value, func(r rune) bool { return unicode.IsSpace(r) || r == ',' }) {
		port, err := strconv.ParseUint(field, 10, 16)
		if err != nil || port == 0 {
			return smbEndpoint{}, errors.New("Invalid Samba listen port")
		}
		ports[uint16(port)] = true
	}
	if timeMachine {
		ports[445] = true
	}
	return smbEndpoint{ip, ports}, nil
}

func (e smbEndpoint) overlaps(ip netip.Addr, port uint16) bool {
	ip = ip.Unmap()
	return e.ports[port] && (ip == e.ip || ip.IsUnspecified())
}

func (m *Manager) InspectConflicts(ctx context.Context, cfg *config.Config, timeMachine bool) (SMBConflicts, error) {
	endpoint, err := configuredSMBEndpoint(cfg, timeMachine)
	if err != nil {
		return SMBConflicts{}, err
	}
	return inspectSMBConflicts(ctx, cfg, endpoint)
}

func (m *Manager) CheckConflicts(ctx context.Context, cfg *config.Config, timeMachine bool) error {
	report, err := m.InspectConflicts(ctx, cfg, timeMachine)
	if err != nil {
		return err
	}
	return report.conflictError(cfg.SMB.ListenIP)
}

// PrepareStart resolves conflicts only when starting the managed service.
func (m *Manager) PrepareStart(ctx context.Context, cfg *config.Config, timeMachine bool) error {
	endpoint, err := configuredSMBEndpoint(cfg, timeMachine)
	if err != nil {
		return err
	}
	report, err := inspectSMBConflicts(ctx, cfg, endpoint)
	if err != nil {
		return err
	}
	conflict := report.conflictError(cfg.SMB.ListenIP)
	if conflict == nil || !cfg.SMB.Enabled || !cfg.SMB.AutoDisableEntwareSamba || cfg.Web.ReadOnly {
		return conflict
	}
	if report.ID == "" {
		if report.Reason != "" {
			return fmt.Errorf("%w: %s", conflict, report.Reason)
		}
		return conflict
	}
	if err := resolveSMBConflicts(ctx, cfg, endpoint, report.ID); err != nil {
		return errors.Join(conflict, err)
	}
	log.Printf("Disabled standalone Entware Samba to free SMB ports on %s", cfg.SMB.ListenIP)
	return m.CheckConflicts(ctx, cfg, timeMachine)
}

func (m *Manager) ResolveConflicts(ctx context.Context, cfg *config.Config, id string) error {
	endpoint, err := configuredSMBEndpoint(cfg, true)
	if err != nil {
		return err
	}
	return resolveSMBConflicts(ctx, cfg, endpoint, id)
}

func (report SMBConflicts) conflictError(listenIP string) error {
	if len(report.Listeners) != 0 {
		first := report.Listeners[0]
		return fmt.Errorf("TCP %d on %s conflicts with %s (%s)", first.Port, listenIP, first.Owner, first.Address)
	}
	if report.Autostart {
		return errors.New(ErrEntwareAutostart)
	}
	return nil
}
