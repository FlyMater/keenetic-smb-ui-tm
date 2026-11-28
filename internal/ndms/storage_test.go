package ndms

import "testing"

func TestUSBFilesystemNameUsesFirmwareCase(t *testing.T) {
	const hfs = "d86f02b0-0f83-3f17-a488-acb99700dad3"
	const efi = "67E3-17ED"
	const disk = `
	media:
	  name: Media1
	  bus: usb
	  partition:
	    uuid: ` + efi + `
	  partition:
	    uuid: ` + hfs + `
`
	const media = "\x1b[K\n" + `
	media:
	  name: FlashStorage
	  bus: mtd
	  partition:
	    uuid: 4D00000
` + disk
	for _, test := range []struct{ uuid, want string }{
		{"D86F02B0-0F83-3F17-A488-ACB99700DAD3", hfs},
		{"67e3-17ed", efi},
		{"4D00000", ""},
	} {
		got, err := usbFilesystemName(media, test.uuid)
		if got != test.want || (err == nil) != (test.want != "") {
			t.Errorf("usbFilesystemName(%q) = %q, %v, want %q", test.uuid, got, err, test.want)
		}
	}
	if _, err := usbFilesystemName(media+disk, efi); err == nil {
		t.Error("duplicate USB filesystem UUID was accepted")
	}
}
