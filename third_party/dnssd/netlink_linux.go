package dnssd

import (
	"context"
	"net"
	"os"
	"syscall"

	"github.com/brutella/dnssd/log"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

func subscribeInterfaceChanges(ctx context.Context) <-chan struct{} {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return nil
	}
	groups := uint32(unix.RTMGRP_LINK | unix.RTMGRP_IPV4_IFADDR | unix.RTMGRP_IPV6_IFADDR)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK, Groups: groups}); err != nil {
		_ = unix.Close(fd)
		return nil
	}
	socket := os.NewFile(uintptr(fd), "dnssd netlink")
	stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
	changes := make(chan struct{}, 1)
	go func() {
		defer close(changes)
		defer socket.Close()
		defer stop()
		buf := make([]byte, 64*1024)
		for {
			n, err := socket.Read(buf)
			if err != nil {
				return
			}
			messages, err := syscall.ParseNetlinkMessage(buf[:n])
			if err != nil {
				return
			}
			for _, msg := range messages {
				switch msg.Header.Type {
				case unix.RTM_NEWLINK, unix.RTM_DELLINK, unix.RTM_NEWADDR, unix.RTM_DELADDR:
					select {
					case changes <- struct{}{}:
					default:
					}
				case unix.NLMSG_OVERRUN, unix.NLMSG_ERROR:
					return
				}
			}
		}
	}()
	return changes
}

// linkSubscribe subscribes to network interface updates (Ethernet cable is plugged in) via the netlink API.
// For simplicity reasons, all network interfaces are re-announced, when network interfaces change.
func (r *responder) linkSubscribe(ctx context.Context) {
	done := make(chan struct{})
	defer close(done)

	ch := make(chan netlink.LinkUpdate, 1)
	if err := netlink.LinkSubscribe(ch, done); err != nil {
		return
	}

	log.Debug.Println("waiting for link updates...")

	for {
		select {
		case update := <-ch:
			iface, err := net.InterfaceByIndex(int(update.Index))
			if err != nil {
				log.Info.Println(err)
				continue
			}

			if isInterfaceUpAndRunning(iface) {
				log.Debug.Printf("interface %s is up", iface.Name)

				addrs, err := iface.Addrs()
				if err == nil {
					log.Debug.Printf("addrs %+v", addrs)
				}
			} else {
				log.Debug.Printf("interface %s is down", iface.Name)
			}

			log.Debug.Println("announcing services after link update")
			r.mutex.Lock()
			r.announce(services(r.managed))
			r.mutex.Unlock()
		case <-ctx.Done():
			return
		}
	}
}

func isInterfaceUpAndRunning(iface *net.Interface) bool {
	return iface.Flags&net.FlagUp == net.FlagUp && iface.Flags&net.FlagRunning == net.FlagRunning
}
