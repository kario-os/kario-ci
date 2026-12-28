package svc

import (
	"net"
	"net/netip"
	"net/url"
	"os"
)

// The apps' own network namespaces (17-app-sandbox.md §4.1): with
// AppNetEnv=1 in the Shell's environment an app that may use the network
// runs in a network namespace of its own, whose loopback is its own. The
// phone's services for apps are at ServiceAddr instead, which every such
// app reaches through its veth: systemd-resolved's stub (the apps'
// resolver configuration names it) and the stand-ins for app servers
// (phone-chatsrv, phone-storesrv: Listen). The Shell puts the address on
// a link of its own, ServiceLink (a dummy), and its firewall lets only
// the phone itself and the apps' veths reach it (netfw.ApplyService). It
// lies just below the apps' veths (package appnet), in the shared address
// space of RFC 6598: a carrier's address there collides with it as with
// theirs.
const (
	AppNetEnv   = "PHONE_APP_NETNS"
	ServiceAddr = "100.115.91.1"
	ServiceLink = "kario-svc"
)

// AppNets: the switch is on and this process is root, as the Shell that
// puts the apps in their namespaces is on the device, and the services
// that see the switch (a drop-in for every phone-* unit gives it to the
// system's, the Shell's environment to those it starts).
func AppNets() bool { return os.Getenv(AppNetEnv) == "1" && os.Geteuid() == 0 }

// AppURL is a server's URL as an app in a namespace of its own reaches
// it: a loopback host is ServiceAddr (where Listen puts the server with
// AppNets, the same port); any other URL is as it was.
func AppURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || !loopback(u.Hostname()) {
		return raw
	}
	if p := u.Port(); p != "" {
		u.Host = net.JoinHostPort(ServiceAddr, p)
	} else {
		u.Host = ServiceAddr
	}
	return u.String()
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.IsLoopback()
}
