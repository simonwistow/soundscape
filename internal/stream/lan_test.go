package stream

import (
	"net"
	"strings"
	"testing"
)

// cidrs makes interface addresses, as net.Interface.Addrs returns them.
func cidrs(t *testing.T, ss ...string) func() ([]net.Addr, error) {
	t.Helper()
	var out []net.Addr
	for _, s := range ss {
		ip, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		n.IP = ip
		out = append(out, n)
	}
	return func() ([]net.Addr, error) { return out, nil }
}

func TestAdvertiseHost(t *testing.T) {
	none := cidrs(t)
	mixed := cidrs(t, "127.0.0.1/8", "fe80::1/64", "169.254.3.4/16", "100.64.0.1/10", "10.0.0.7/24")
	for _, tc := range []struct {
		name, listen, speaker string
		addrs                 func() ([]net.Addr, error)
		want, wantErr         string
	}{
		{"listen address", "192.168.1.5", "", none, "192.168.1.5", ""},
		{"0.0.0.0 names no address", "0.0.0.0", "", mixed, "10.0.0.7", ""},
		{":: names no address", "::", "", mixed, "10.0.0.7", ""},
		{"route to the speaker", "", "127.0.0.1", none, "127.0.0.1", ""},
		{"private over CGNAT", "", "", mixed, "10.0.0.7", ""},
		{"CGNAT if nothing else", "", "", cidrs(t, "127.0.0.1/8", "100.64.0.1/10"), "100.64.0.1", ""},
		{"only loopback and link-local", "", "", cidrs(t, "127.0.0.1/8", "169.254.3.4/16", "fe80::1/64"), "", "give the address"},
	} {
		got, err := advertiseHost(tc.listen, tc.speaker, tc.addrs)
		switch {
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: %q, %v; want an error mentioning %q", tc.name, got, err, tc.wantErr)
		case tc.wantErr == "" && (err != nil || got != tc.want):
			t.Errorf("%s: %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
}

func TestURLs(t *testing.T) {
	if got, want := streamURL("10.0.0.7", 8000), "http://10.0.0.7:8000/stream.mp3"; got != want {
		t.Errorf("streamURL = %q, want %q", got, want)
	}
	if got, want := sonosURI("10.0.0.7", 8000), "x-rincon-mp3radio://10.0.0.7:8000/stream.mp3"; got != want {
		t.Errorf("sonosURI = %q, want %q", got, want)
	}
	if got, want := streamURL("fd00::7", 8000), "http://[fd00::7]:8000/stream.mp3"; got != want {
		t.Errorf("streamURL = %q, want %q", got, want)
	}
}
