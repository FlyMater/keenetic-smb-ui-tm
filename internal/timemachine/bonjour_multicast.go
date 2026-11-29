package timemachine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/brutella/dnssd"
)

// Keenetic's Avahi can run without D-Bus. Publish the backup address independently
// so it does not share the router's Bonjour hostname or reverse record.
type multicastBonjour struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func multicastServices(a Announcement, iface *net.Interface) ([]dnssd.Service, error) {
	ip := net.ParseIP(a.IP).To4()
	if ip == nil {
		return nil, errors.New("Time Machine Bonjour requires an IPv4 address")
	}
	instance := strings.TrimSuffix(a.Host(), ".local")
	base := dnssd.Config{Name: instance, Host: instance, Domain: "local", IPs: []net.IP{ip}, Ifaces: []string{iface.Name}}
	smb := base
	smb.Type, smb.Port = "_smb._tcp", 445
	adisk := base
	adisk.Type, adisk.Port, adisk.Text = "_adisk._tcp", 9, map[string]string{}
	for _, record := range a.diskRecords() {
		key, value, _ := strings.Cut(string(record), "=")
		adisk.Text[key] = value
	}
	services := make([]dnssd.Service, 0, 2)
	for _, cfg := range []dnssd.Config{smb, adisk} {
		service, err := dnssd.NewService(cfg)
		if err != nil {
			return nil, err
		}
		services = append(services, service)
	}
	return services, nil
}

func startMulticastBonjour(a Announcement, iface *net.Interface) (*multicastBonjour, error) {
	services, err := multicastServices(a, iface)
	if err != nil {
		return nil, err
	}
	responder, err := dnssd.NewResponderWithInterfaceSnapshot(iface.Name)
	if err != nil {
		return nil, fmt.Errorf("Time Machine mDNS unavailable: %w", err)
	}
	for _, service := range services {
		// Before Respond, Add queues the service for probing and registration.
		if _, err := responder.Add(service); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &multicastBonjour{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(m.done)
		_ = responder.Respond(ctx)
	}()
	return m, nil
}

func (m *multicastBonjour) running() bool {
	select {
	case <-m.done:
		return false
	default:
		return true
	}
}

func (m *multicastBonjour) stop() {
	m.cancel()
	<-m.done
}
