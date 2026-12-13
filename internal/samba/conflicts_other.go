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

func resolveSMBConflicts(context.Context, *config.Config, smbEndpoint, string) error {
	return errors.New(errInspectSMB)
}
