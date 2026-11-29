package timemachine

import (
	"context"
	"errors"
)

type USBDevice struct {
	Name       string `json:"name"`
	Size       uint64 `json:"size"`
	ID         string `json:"id,omitempty"`
	UUID       string `json:"uuid,omitempty"`
	Filesystem string `json:"filesystem,omitempty"`
	Label      string `json:"label,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type USBDisk struct {
	USBDevice
	Partitions []USBDevice `json:"partitions"`
	SMART      SMARTDevice `json:"-"`
}

type DiskFormat struct {
	Name   string `json:"name"`
	Reason string `json:"reason,omitempty"`
}

type FormatPlan struct {
	Disk        USBDevice   `json:"disk"`
	Devices     []USBDevice `json:"devices"`
	MountedUUID []string    `json:"-"`
	managed     []formattedMount
	identity    string
	confirmed   string
}

func (p FormatPlan) SameTarget(other FormatPlan) bool {
	return p.identity == other.identity
}

func (p FormatPlan) SameConfirmation(other FormatPlan) bool {
	return p.SameTarget(other) && p.confirmed == other.confirmed
}

type FormatTarget struct {
	Disk        string `json:"disk"`
	DiskID      string `json:"disk_id"`
	Partition   string `json:"partition,omitempty"`
	PartitionID string `json:"partition_id,omitempty"`
	Format      string `json:"format"`
}

type FormatProtection struct {
	Paths         []string
	ManagedMounts []string
	BackupUUIDs   []string
}

type FormatResult struct {
	UUID                 string
	Stage                string
	partition            USBDevice
	sysfs, device, stamp string
}

type formattedMount struct {
	result FormatResult
	id     string
}

type FormatInventory struct {
	Disks                []USBDisk    `json:"disks"`
	Formats              []DiskFormat `json:"formats"`
	ExcludedDisks        []USBDisk    `json:"-"`
	UUIDProbeUnavailable bool         `json:"-"`
}

var (
	errFormatUnavailable = errors.New("Cannot verify USB storage for formatting")
	errFormatTarget      = errors.New("USB disk or partition changed or is unavailable")
	errProtectedDisk     = errors.New("USB storage is in use by the system or Time Machine")
	errUnknownSwap       = errors.New("Cannot identify an active swap device")
	errBusyDisk          = errors.New("USB storage has a busy or unrecognized mount")
)

// FormatProgress reports the stage before executing it. Writing becomes true
// immediately before the first destructive command.
type FormatProgress func(stage string, writing bool)

type DiskFormatter interface {
	Inventory(context.Context) (FormatInventory, error)
	Prepare(context.Context, FormatTarget, FormatProtection) (FormatPlan, error)
	Format(context.Context, FormatTarget, FormatProtection, FormatPlan, FormatProgress) (FormatResult, error)
}

type USBFormatter struct{}
