package stream

import (
	"errors"
	"net"
	"strconv"
)

// advertiseHost works out the address a player on the LAN can reach the
// stream at, as the stream listens on every interface unless told not to:
//
//  1. listenHost, the address the stream is bound to, unless that is
//     every interface;
//  2. with a speaker, the local address that routes to it;
//  3. else the first IPv4 address addrs gives, private ones first,
//     leaving out loopback and link-local ones.
func advertiseHost(listenHost, speaker string, addrs func() ([]net.Addr, error)) (string, error) {
	if ip := net.ParseIP(listenHost); ip != nil && !ip.IsUnspecified() {
		return listenHost, nil
	}
	if speaker != "" {
		// Dialling UDP sends nothing: it only picks the route.
		if conn, err := net.Dial("udp", net.JoinHostPort(speaker, "1400")); err == nil {
			host, _, _ := net.SplitHostPort(conn.LocalAddr().String())
			conn.Close()
			return host, nil
		}
	}

	as, err := addrs()
	if err != nil {
		return "", err
	}
	var other string
	for _, a := range as {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := n.IP.To4()
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		if ip.IsPrivate() {
			return ip.String(), nil
		}
		if other == "" {
			other = ip.String()
		}
	}
	if other != "" {
		return other, nil
	}
	return "", errors.New("can't tell which address the LAN reaches this machine at: give the address, as --output stream:IP:PORT")
}

// upAddrs is the addresses of the network interfaces that are up.
func upAddrs() ([]net.Addr, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []net.Addr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, err := iface.Addrs()
		if err != nil {
			continue
		}
		out = append(out, as...)
	}
	return out, nil
}

// streamURL is the stream's URL at host and port.
func streamURL(host string, port int) string {
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + Path
}

// sonosURI is the stream's URL as Sonos takes it, to play as an endless
// radio station rather than a track.
func sonosURI(host string, port int) string {
	return "x-rincon-mp3radio://" + net.JoinHostPort(host, strconv.Itoa(port)) + Path
}
