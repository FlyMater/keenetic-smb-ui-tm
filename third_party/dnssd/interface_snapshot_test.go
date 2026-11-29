package dnssd

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func testNetworkInterfaces(index int, cidrs ...string) *networkInterfaces {
	iface := &net.Interface{Index: index, Name: "test-lan", Flags: net.FlagUp | net.FlagRunning | net.FlagMulticast}
	entry := &interfaceAddresses{iface: iface}
	for _, cidr := range cidrs {
		ip, network, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(err)
		}
		entry.networks = append(entry.networks, network)
		entry.ips = append(entry.ips, ip)
	}
	return &networkInterfaces{
		ordered: []*interfaceAddresses{entry},
		byIndex: map[int]*interfaceAddresses{index: entry},
		byName:  map[string]*interfaceAddresses{iface.Name: entry},
	}
}

func TestInterfaceSnapshotPacketAndConflictLookups(t *testing.T) {
	snapshot := testNetworkInterfaces(42, "192.0.2.10/24", "2001:db8::10/64")
	loads := 0
	cache := &interfaceSnapshot{load: func() (*networkInterfaces, error) {
		loads++
		return snapshot, nil
	}}
	if _, err := cache.refresh(); err != nil {
		t.Fatal(err)
	}
	conn := &mdnsConn{interfaces: cache, interfaceName: "test-lan"}
	r := newResponder(conn)
	r.interfaceConn = conn
	service := Service{Host: "backup", Domain: "local", Ifaces: []string{"test-lan"}}
	if _, err := r.Add(service); err != nil {
		t.Fatal(err)
	}
	handle := r.unmanaged[0]
	handle.service = handle.service.Copy()
	name := handle.service.Hostname()
	sources := []net.IP{net.ParseIP("192.0.2.11"), net.ParseIP("2001:db8::11")}
	for i := 0; i < 20; i++ {
		for _, source := range sources {
			iface := conn.packetInterface(42, "", source)
			if iface != snapshot.byIndex[42].iface {
				t.Fatalf("packet from %s used interface %v", source, iface)
			}
			ownV4 := &dns.A{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeA}, A: net.ParseIP("192.0.2.10")}
			ownV6 := &dns.AAAA{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeAAAA}, AAAA: net.ParseIP("2001:db8::10")}
			msg := &dns.Msg{Answer: []dns.RR{ownV4, ownV6}}
			req := &Request{msg: msg, iface: iface, from: &net.UDPAddr{IP: source}}
			if containsConflictingAnswers(req, handle) {
				t.Fatal("own address was treated as a conflict")
			}
			foreign := *ownV4
			foreign.A = net.ParseIP("192.0.2.99")
			msg.Answer = []dns.RR{&foreign}
			if !containsConflictingAnswers(req, handle) {
				t.Fatal("conflicting address was ignored")
			}
		}
	}
	if conn.packetInterface(99, "", sources[0]) != nil {
		t.Fatal("unknown interface index was accepted")
	}
	if conn.packetInterface(0, "", sources[0]) == nil || conn.packetInterface(0, "test-lan", sources[1]) == nil {
		t.Fatal("lookup without interface metadata did not reuse the snapshot")
	}
	if loads != 1 {
		t.Fatalf("snapshot loaded %d times while handling packets", loads)
	}
}

func TestInterfaceSnapshotRefreshAndPolling(t *testing.T) {
	cache := &interfaceSnapshot{}
	initial := testNetworkInterfaces(42, "192.0.2.10/24")
	moved := testNetworkInterfaces(43, "192.0.2.11/24")
	loads := 0
	cache.load = func() (*networkInterfaces, error) {
		loads++
		if loads == 1 {
			return initial, nil
		}
		if loads == 2 {
			return moved, nil
		}
		return testNetworkInterfaces(43, "192.0.2.12/24"), nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan struct{}, 1)
	snapshots := make(chan *networkInterfaces, 3)
	done := make(chan struct{})
	go func() {
		defer close(done)
		cache.watch(ctx, events, 5*time.Millisecond, func(snapshot *networkInterfaces) {
			select {
			case snapshots <- snapshot:
			case <-ctx.Done():
			}
		})
	}()

	assertSnapshot := func(index int, ip string) {
		t.Helper()
		select {
		case snapshot := <-snapshots:
			entry := snapshot.byIndex[index]
			if entry == nil || !entry.ips[0].Equal(net.ParseIP(ip)) {
				t.Fatalf("snapshot missing interface %d with address %s", index, ip)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for interface refresh")
		}
	}
	assertSnapshot(42, "192.0.2.10")
	events <- struct{}{}
	assertSnapshot(43, "192.0.2.11")
	close(events)
	assertSnapshot(43, "192.0.2.12")
	cancel()
	<-done

	cache.load = func() (*networkInterfaces, error) { return nil, errors.New("unavailable") }
	before := cache.current.Load()
	if _, err := cache.refresh(); err == nil || cache.current.Load() != before {
		t.Fatal("failed refresh discarded the last successful snapshot")
	}
}

func TestInterfaceSnapshotPollsWithoutSubscription(t *testing.T) {
	cache := &interfaceSnapshot{load: func() (*networkInterfaces, error) {
		return testNetworkInterfaces(42, "192.0.2.10/24"), nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	refreshes := 0
	cache.watch(ctx, nil, time.Millisecond, func(*networkInterfaces) {
		refreshes++
		if refreshes == 2 {
			cancel()
		}
	})
	if refreshes < 2 {
		t.Fatal("missing subscription did not start periodic refresh")
	}
}

func TestInterfaceSnapshotRejoinsMulticastAfterInterfaceReplacement(t *testing.T) {
	original := testNetworkInterfaces(42, "192.0.2.10/24").byIndex[42].iface
	replacement := testNetworkInterfaces(43, "192.0.2.10/24").byIndex[43].iface
	var joined *net.Interface
	var joins, leaves []int
	join := func(iface *net.Interface, _ net.Addr) error {
		joins = append(joins, iface.Index)
		return nil
	}
	leave := func(iface *net.Interface, _ net.Addr) error {
		leaves = append(leaves, iface.Index)
		return nil
	}
	group := AddrIPv4LinkLocalMulticast
	updateMulticastGroup(&joined, original, group, join, leave)
	updateMulticastGroup(&joined, original, group, join, leave)
	updateMulticastGroup(&joined, nil, group, join, leave)
	updateMulticastGroup(&joined, replacement, group, join, leave)
	if joined != replacement || len(joins) != 2 || joins[0] != 42 || joins[1] != 43 || len(leaves) != 1 || leaves[0] != 42 {
		t.Fatalf("unexpected multicast memberships: join %v, leave %v", joins, leaves)
	}
}
