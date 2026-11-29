package dnssd

import (
	"context"
	"fmt"
	"net"
	"reflect"
	"sync/atomic"
	"time"
)

type interfaceAddresses struct {
	iface    *net.Interface
	networks []*net.IPNet
	ips      []net.IP
}

type networkInterfaces struct {
	ordered []*interfaceAddresses
	byIndex map[int]*interfaceAddresses
	byName  map[string]*interfaceAddresses
}

// Snapshots are immutable after publication to the packet readers.
type interfaceSnapshot struct {
	current atomic.Pointer[networkInterfaces]
	load    func() (*networkInterfaces, error)
}

func readNetworkInterfaces() (*networkInterfaces, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	snapshot := &networkInterfaces{
		byIndex: make(map[int]*interfaceAddresses, len(ifaces)),
		byName:  make(map[string]*interfaceAddresses, len(ifaces)),
	}
	for _, iface := range ifaces {
		iface := iface
		addrs, err := iface.Addrs()
		if err != nil {
			return nil, fmt.Errorf("read addresses of %s: %w", iface.Name, err)
		}
		entry := &interfaceAddresses{iface: &iface}
		for _, addr := range addrs {
			if network, ok := addr.(*net.IPNet); ok {
				entry.networks = append(entry.networks, network)
				entry.ips = append(entry.ips, network.IP)
			}
		}
		snapshot.ordered = append(snapshot.ordered, entry)
		snapshot.byIndex[iface.Index] = entry
		snapshot.byName[iface.Name] = entry
	}
	return snapshot, nil
}

func (s *interfaceSnapshot) refresh() (*networkInterfaces, error) {
	next, err := s.load()
	if err == nil {
		s.current.Store(next)
	}
	return next, err
}

func (s *interfaceSnapshot) watch(ctx context.Context, changes <-chan struct{}, interval time.Duration, updated func(*networkInterfaces)) {
	refresh := func() {
		if next, err := s.refresh(); err == nil {
			updated(next)
		}
	}
	// Refresh after subscribing to cover changes since the initial snapshot.
	refresh()
	if changes != nil {
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-changes:
				if !ok {
					pollInterfaces(ctx, interval, refresh)
					return
				}
				refresh()
			}
		}
		return
	}
	pollInterfaces(ctx, interval, refresh)
}

func pollInterfaces(ctx context.Context, interval time.Duration, refresh func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}

func (s *networkInterfaces) find(index int, zone string, source net.IP) *interfaceAddresses {
	if index != 0 {
		return s.byIndex[index]
	}
	if zone != "" {
		return s.byName[zone]
	}
	for _, entry := range s.ordered {
		if entry.iface.Flags&net.FlagRunning == 0 {
			continue
		}
		for _, network := range entry.networks {
			if network.Contains(source) {
				return entry
			}
		}
	}
	return nil
}

func (r *responder) watchInterfaces(ctx context.Context) func() {
	conn := r.interfaceConn
	ctx, cancel := context.WithCancel(ctx)
	changes := subscribeInterfaceChanges(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		previous := conn.interfaces.current.Load().byName[conn.interfaceName]
		conn.interfaces.watch(ctx, changes, 30*time.Second, func(snapshot *networkInterfaces) {
			entry := snapshot.byName[conn.interfaceName]
			rejoined := conn.syncMulticastGroups(entry)
			changed := !reflect.DeepEqual(previous, entry)
			previous = entry
			if entry != nil && (rejoined || changed) {
				r.mutex.Lock()
				r.announce(services(r.managed))
				r.mutex.Unlock()
			}
		})
	}()
	return func() {
		cancel()
		<-done
	}
}
