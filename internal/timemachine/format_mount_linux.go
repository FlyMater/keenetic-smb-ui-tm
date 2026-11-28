package timemachine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

const formattedMountRoot = "/tmp/keenetic-smb-ui-formatted"

var formattedUUID = regexp.MustCompile("^[0-9a-f-]{4,64}$")
var errUUIDAmbiguous = errors.New("USB volume UUID is ambiguous")

func isFormattedMount(path string) bool {
	return filepath.Dir(path) == formattedMountRoot && formattedUUID.MatchString(filepath.Base(path))
}

func (b usbBlock) formattedResult() FormatResult {
	return FormatResult{UUID: b.UUID, partition: b.USBDevice, sysfs: b.sysfs, device: b.device, stamp: b.stamp}
}

// VerifyFormattedVolume rejects a replaced device, a changed signature or a
// second USB block device with the same UUID, including unmounted devices.
func (r FormatResult) VerifyFormattedVolume(ctx context.Context) error {
	if !formattedUUID.MatchString(r.UUID) || r.partition.Filesystem == "" {
		return errFormatTarget
	}
	_, tools := formatTools()
	if tools["blkid"] == "" {
		return errFormatUnavailable
	}
	disks, err := scanUSB(ctx, tools["blkid"])
	if err != nil {
		return err
	}
	blocks := make([]usbBlock, 0, len(disks))
	for _, disk := range disks {
		blocks = append(blocks, disk.usbBlock)
		blocks = append(blocks, disk.partitions...)
	}
	return r.verifyBlocks(blocks)
}

func (r FormatResult) verifyBlocks(blocks []usbBlock) error {
	matches := 0
	verified := false
	for _, block := range blocks {
		if !strings.EqualFold(block.UUID, r.UUID) {
			continue
		}
		matches++
		verified = verified || block.device == r.device && block.stamp == r.stamp && block.sysfs == r.sysfs &&
			block.Filesystem == r.partition.Filesystem && block.Reason == ""
	}
	if matches > 1 {
		return errUUIDAmbiguous
	}
	if !verified {
		return errFormatTarget
	}
	return nil
}

// MountFormattedVolume is only for an identified result of this formatter.
// Keep both the block device and the mount directory pinned through mount(2).
func (r FormatResult) MountFormattedVolume(ctx context.Context) error {
	if err := r.VerifyFormattedVolume(ctx); err != nil {
		return err
	}
	mounts, err := currentMounts()
	if err != nil {
		return err
	}
	path := filepath.Join(formattedMountRoot, r.UUID)
	if slices.ContainsFunc(mounts, func(m mount) bool {
		return mountBlock(m) == r.device || m.path == path
	}) {
		return errBusyDisk
	}
	root, err := formattedMountDirectory(formattedMountRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := syscall.Mkdirat(int(root.Fd()), r.UUID, 0755); err != nil && !errors.Is(err, syscall.EEXIST) {
		return err
	}
	fd, err := syscall.Openat(int(root.Fd()), r.UUID, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), path)
	defer dir.Close()
	entries, err := dir.Readdirnames(1)
	if len(entries) != 0 || (err != nil && !errors.Is(err, io.EOF)) {
		return errBusyDisk
	}
	if err := verifyMountDirectory(dir); err != nil {
		return err
	}
	mounts, err = currentMounts()
	if err != nil {
		return err
	}
	id, err := fdMountID(fd)
	if err != nil || coveringMount(mounts, path).id != id || slices.ContainsFunc(mounts, func(m mount) bool {
		return mountBlock(m) == r.device || m.path == path
	}) {
		return errBusyDisk
	}
	block := usbBlock{USBDevice: r.partition, sysfs: r.sysfs, device: r.device, stamp: r.stamp}
	file, err := block.open(syscall.O_RDONLY)
	if err != nil {
		return err
	}
	defer file.Close()
	_, tools := formatTools()
	signature, err := probeBlock(ctx, tools["blkid"], file)
	if err != nil {
		return err
	}
	fields := strings.Split(signature, "\n")
	if !slices.Contains(fields, "TYPE="+r.partition.Filesystem) || !containsFold(fields, "UUID="+r.UUID) {
		return errFormatTarget
	}
	drivers, err := os.ReadFile("/proc/filesystems")
	if err != nil {
		return err
	}
	driver := formattedMountDriver(r.partition.Filesystem, strings.Fields(string(drivers)))
	if driver == "" {
		return errors.New("No kernel driver is available to mount the formatted USB volume")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	flags := uintptr(syscall.MS_NODEV | syscall.MS_NOSUID | syscall.MS_NOEXEC | syscall.MS_NOATIME)
	if err := syscall.Mount(fmt.Sprintf("/proc/self/fd/%d", file.Fd()), fmt.Sprintf("/proc/self/fd/%d", dir.Fd()), driver, flags, ""); err != nil {
		return fmt.Errorf("Cannot mount the formatted USB volume using %s: %w", driver, err)
	}
	mounts, err = currentMounts()
	if err != nil {
		return err
	}
	m := coveringMount(mounts, path)
	if m.path != path || mountBlock(m) != r.device {
		return errFormatTarget
	}
	if m.readOnly {
		return errors.Join(errors.New(readOnlyVolume), syscall.Unmount(path, 0))
	}
	return nil
}

func formattedMountDriver(format string, available []string) string {
	var drivers []string
	switch format {
	case "hfsplus":
		drivers = []string{"thfsplus", "hfsplus"}
	case "ext4":
		drivers = []string{"ext4"}
	case "ntfs":
		drivers = []string{"tntfs", "ntfs3", "ufsd"}
	}
	for _, driver := range drivers {
		if slices.Contains(available, driver) {
			return driver
		}
	}
	return ""
}

func formattedMountDirectory(path string) (*os.File, error) {
	if err := os.Mkdir(path, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), path)
	if err := verifyMountDirectory(dir); err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func verifyMountDirectory(dir *os.File) error {
	info, err := dir.Stat()
	if err != nil {
		return err
	}
	if info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return errBusyDisk
	}
	return nil
}

// DetachFormattedMounts returns a rollback action for mounts it removed.
func (p FormatPlan) DetachFormattedMounts() (func(context.Context) error, error) {
	var detached []FormatResult
	restore := func(ctx context.Context) error {
		var err error
		for _, result := range detached {
			mounts, readErr := currentMounts()
			if readErr == nil && slices.ContainsFunc(mounts, func(m mount) bool { return mountBlock(m) == result.device }) {
				continue
			}
			err = errors.Join(err, result.MountFormattedVolume(ctx))
		}
		return err
	}
	for _, item := range p.managed {
		path := filepath.Join(formattedMountRoot, item.result.UUID)
		mounts, err := currentMounts()
		if err != nil {
			return restore, err
		}
		m := coveringMount(mounts, path)
		if m.path != path || m.id != item.id || mountBlock(m) != item.result.device {
			return restore, errFormatTarget
		}
		if err := syscall.Unmount(path, 0); err != nil {
			return restore, err
		}
		detached = append(detached, item.result)
	}
	return restore, nil
}
