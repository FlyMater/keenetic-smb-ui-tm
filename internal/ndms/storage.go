package ndms

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var volumeID = regexp.MustCompile(`^[0-9a-fA-F-]{4,64}$`)

// SetUSBMount requests a mount operation for one filesystem through NDMS.
// Callers verify the result against mountinfo.
func SetUSBMount(ctx context.Context, uuid string, mounted bool) error {
	if !volumeID.MatchString(uuid) {
		return errors.New("Invalid USB filesystem UUID")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	media, err := command(ctx, "show media").CombinedOutput()
	if err != nil {
		return fmt.Errorf("Keenetic USB inventory failed: %w %s", err, strings.TrimSpace(stripANSI(string(media))))
	}
	filesystem, err := usbFilesystemName(string(media), uuid)
	if err != nil {
		return err
	}
	query := "system mount "
	action := "mount"
	if !mounted {
		query = "no system mount "
		action = "unmount"
	}
	out, err := command(ctx, query+filesystem+":").CombinedOutput()
	if err != nil {
		return fmt.Errorf("Keenetic USB %s of %s failed: %w %s", action, filesystem, err, strings.TrimSpace(stripANSI(string(out))))
	}
	return nil
}

func usbFilesystemName(media, uuid string) (string, error) {
	var name string
	var usb bool
	for _, line := range strings.Split(stripANSI(media), "\n") {
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "media":
			usb = false
		case "bus":
			usb = value == "usb"
		case "uuid":
			if !usb || !strings.EqualFold(value, uuid) {
				continue
			}
			if name != "" {
				return "", fmt.Errorf("Keenetic reports multiple USB filesystems with UUID %s", uuid)
			}
			name = value
		}
	}
	if name == "" {
		return "", fmt.Errorf("Keenetic USB filesystem %s was not found", uuid)
	}
	return name, nil
}
