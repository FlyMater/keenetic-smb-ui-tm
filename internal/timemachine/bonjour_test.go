package timemachine

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBonjourUsesDedicatedAddress(t *testing.T) {
	a := Announcement{IP: "192.168.160.2", Shares: []string{"Mac Studio"}}
	if got := a.Host(); got != "keenetic-tm-192-168-160-2.local" {
		t.Fatalf("unexpected Bonjour host %q", got)
	}
}

func TestBonjourPublication(t *testing.T) {
	iface, ip := os.Getenv("KEENETIC_TEST_AVAHI_IF"), os.Getenv("KEENETIC_TEST_AVAHI_IP")
	if iface == "" || ip == "" {
		t.Skip("requires an isolated D-Bus and Avahi")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var b Bonjour
	defer b.Close()
	a := Announcement{Interface: iface, IP: ip, Shares: []string{"Mac Backup", "Other Mac"}}
	if err := b.Publish(ctx, a); err != nil {
		t.Fatal(err)
	}
	for _, service := range []string{"_smb._tcp", "_adisk._tcp"} {
		out, err := exec.CommandContext(ctx, "avahi-browse", "-prt", service).CombinedOutput()
		if err != nil || !strings.Contains(string(out), a.Host()+";"+ip+";") {
			t.Fatalf("%s did not resolve to the configured IP: %v: %s", service, err, out)
		}
		if service == "_adisk._tcp" && (!strings.Contains(string(out), "dk0=adVN=Mac Backup") ||
			!strings.Contains(string(out), "dk1=adVN=Other Mac")) {
			t.Fatalf("missing backup share in %s: %s", service, out)
		}
	}
}

func TestBonjourUnavailable(t *testing.T) {
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) == 0 {
		t.Skip("no network interfaces")
	}
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "missing-socket"))
	var b Bonjour
	err = b.Publish(context.Background(), Announcement{Interface: ifaces[0].Name, IP: "invalid", Shares: []string{"Mac"}})
	if err == nil || !strings.Contains(err.Error(), "D-Bus") || !strings.Contains(err.Error(), "IPv4") {
		t.Fatalf("expected both publication errors, got %v", err)
	}
	if b.group != nil || b.conn != nil || b.mdns != nil {
		t.Fatal("failed publication retained an active publisher")
	}
}

func TestMulticastBonjourUsesDedicatedAddressAndInterface(t *testing.T) {
	a := Announcement{IP: "192.168.1.250", Shares: []string{"TimeMachine", "Other Mac"}}
	services, err := multicastServices(a, &net.Interface{Name: "br0"})
	if err != nil {
		t.Fatal(err)
	}
	if len(services) != 2 || services[0].Type != "_smb._tcp" || services[0].Port != 445 ||
		services[1].Type != "_adisk._tcp" || services[1].Port != 9 {
		t.Fatalf("unexpected services: %+v", services)
	}
	for _, service := range services {
		if service.Hostname() != a.Host()+"." || !service.IsVisibleAtInterface("br0") ||
			service.IsVisibleAtInterface("wan0") || len(service.IPs) != 1 || !service.IPs[0].Equal(net.ParseIP(a.IP)) {
			t.Fatalf("unexpected host, interface, or IP: %+v", service)
		}
	}
	if txt := services[1].Text; txt["sys"] != "adVF=0x100" || txt["dk0"] != "adVN=TimeMachine,adVF=0x82" ||
		txt["dk1"] != "adVN=Other Mac,adVF=0x82" {
		t.Fatalf("unexpected Time Machine records: %v", txt)
	}
}

func TestBonjourDiskRecords(t *testing.T) {
	a := Announcement{Shares: []string{"First Mac", "Second Mac"}}
	records := a.diskRecords()
	if len(records) != 3 || string(records[0]) != "sys=adVF=0x100" ||
		string(records[1]) != "dk0=adVN=First Mac,adVF=0x82" ||
		string(records[2]) != "dk1=adVN=Second Mac,adVF=0x82" {
		t.Fatalf("unexpected Time Machine DNS records: %q", records)
	}
}
