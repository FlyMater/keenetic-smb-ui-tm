package timemachine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// USBDeviceForSMART validates a listed disk against the live USB inventory.
func USBDeviceForSMART(name, token string) SMARTDevice {
	if name == "." || name == ".." || !filepath.IsLocal(name) || filepath.Base(name) != name || token == "" {
		return SMARTDevice{}
	}
	sysfs, err := filepath.EvalSymlinks(filepath.Join("/sys/block", name))
	if err != nil {
		return SMARTDevice{}
	}
	disk := physicalDevice(sysValue(sysfs, "dev"))
	if !disk.usb || disk.composite || disk.name != sysfs {
		return SMARTDevice{}
	}
	mounts, err := currentMounts()
	if err != nil {
		return SMARTDevice{}
	}
	entware, err := entwareDevice(mounts, "/opt")
	if err != nil || disk.name == entware.name {
		return SMARTDevice{}
	}
	device := smartDevice(filepath.Join("/dev", name))
	if device.Token() != token {
		return SMARTDevice{}
	}
	return device
}

// SMARTDevices resolves overview rows to a single physical block device each.
func SMARTDevices(paths []string, root string) map[string]SMARTDevice {
	if len(paths) == 0 {
		return nil
	}
	mounts, err := currentMounts()
	if err != nil {
		return nil
	}
	devices := make(map[string]SMARTDevice)
	for _, path := range paths {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		m := coveringMount(mounts, real)
		if path != root && m.path != real {
			continue
		}
		disk := smartMountDevice(m)
		if disk.name == "" || disk.composite {
			continue
		}
		if backing, err := os.ReadFile(filepath.Join(disk.name, "loop", "backing_file")); err == nil {
			disk = smartMountDevice(coveringMount(mounts, strings.TrimSpace(string(backing))))
		}
		if disk.name == "" || disk.composite {
			continue
		}
		if device := smartDevice(filepath.Join("/dev", filepath.Base(disk.name))); device.Path != "" {
			devices[path] = device
		}
	}
	return devices
}

func smartMountDevice(m mount) blockDevice {
	switch m.filesystem {
	case "", "cifs", "smb3":
		return blockDevice{}
	case "btrfs":
		// The mount source of a multi-device Btrfs filesystem only names one member.
		block := mountBlock(m)
		if block == "" {
			return blockDevice{}
		}
		part, err := filepath.EvalSymlinks(filepath.Join("/sys/dev/block", block))
		if err != nil {
			return blockDevice{}
		}
		filesystems, _ := filepath.Glob("/sys/fs/btrfs/*/devices")
		for _, fs := range filesystems {
			members, err := os.ReadDir(fs)
			if err == nil && len(members) == 1 && members[0].Name() == filepath.Base(part) {
				return mountDevice(m)
			}
		}
		return blockDevice{}
	default:
		return mountDevice(m)
	}
}

func smartDevice(path string) SMARTDevice {
	majorMinor := deviceMajorMinor(path)
	if majorMinor == "" {
		return SMARTDevice{}
	}
	sysfs, err := filepath.EvalSymlinks(filepath.Join("/sys/dev/block", majorMinor))
	if err != nil || Contains("/sys/devices/virtual", sysfs) || filepath.Base(sysfs) != filepath.Base(path) {
		return SMARTDevice{}
	}
	info, err := os.Stat(sysfs)
	if err != nil {
		return SMARTDevice{}
	}
	sequence, _ := os.ReadFile(filepath.Join(sysfs, "diskseq"))
	stat := info.Sys().(*syscall.Stat_t)
	id := fmt.Sprintf("%s:%s:%d:%v:%s", sysfs, majorMinor, stat.Ino, stat.Ctim, sequence)
	return SMARTDevice{Path: path, id: id}
}

// Present checks that the device node still refers to the same physical disk.
func (d SMARTDevice) Present() bool { return d.Path != "" && d == smartDevice(d.Path) }
