//go:build !linux

package samba

import (
	"context"
	"errors"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
)

func inspectSMBConflicts(context.Context, *config.Config, smbEndpoint) (SMBConflicts, error) {
	return SMBConflicts{}, nil
}

func (m *Manager) ResolveConflicts(context.Context, *config.Config, string) error {
	return errors.New(errInspectSMB)
}
