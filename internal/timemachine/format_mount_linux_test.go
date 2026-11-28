package timemachine

import (
	"errors"
	"testing"
)

func TestFormattedVolumeIdentity(t *testing.T) {
	original := usbBlock{
		USBDevice: USBDevice{Name: "sdb1", UUID: "abcd-1234", Filesystem: "hfsplus"},
		sysfs:     "/sys/test/sdb/sdb1", device: "8:17", stamp: "original",
	}
	result := original.formattedResult()
	replaced := original
	replaced.stamp = "replaced"
	clone := original
	clone.sysfs, clone.device = "/sys/test/sdc/sdc1", "8:33"
	wrongType := original
	wrongType.Filesystem = "ext4"
	for _, test := range []struct {
		name   string
		blocks []usbBlock
		want   error
	}{
		{"same partition", []usbBlock{original}, nil},
		{"replacement", []usbBlock{replaced}, errFormatTarget},
		{"filesystem changed", []usbBlock{wrongType}, errFormatTarget},
		{"UUID cloned", []usbBlock{clone, original}, errUUIDAmbiguous},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := result.verifyBlocks(test.blocks); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
	if result.Matches(Volume{UUID: original.UUID, ReadOnly: true}) {
		t.Fatal("read-only mount accepted")
	}
}

func TestFormattedVolumeDriver(t *testing.T) {
	if got := formattedMountDriver("hfsplus", []string{"hfsplus", "thfsplus", "ext4"}); got != "thfsplus" {
		t.Fatalf("got %q, want thfsplus", got)
	}
	if got := formattedMountDriver("hfsplus", []string{"ext4"}); got != "" {
		t.Fatalf("selected unrelated driver %q", got)
	}
}
