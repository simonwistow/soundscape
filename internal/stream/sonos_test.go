package stream

import (
	"context"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// soapCall is one request a fake Sonos took.
type soapCall struct {
	path, action, contentType string
	body                      []byte
}

// fakeSonos answers AVTransport calls, replying with reply's status and
// body for an action it names and with an empty success otherwise.
func fakeSonos(t *testing.T, reply map[string]struct {
	status int
	body   string
}) (*httptest.Server, func() []soapCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []soapCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		action := r.Header.Get("SOAPACTION")
		mu.Lock()
		calls = append(calls, soapCall{r.URL.Path, action, r.Header.Get("Content-Type"), b})
		mu.Unlock()
		for name, rep := range reply {
			if strings.HasSuffix(strings.Trim(action, `"`), "#"+name) {
				w.WriteHeader(rep.status)
				io.WriteString(w, rep.body)
				return
			}
		}
		io.WriteString(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body/></s:Envelope>`)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []soapCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]soapCall(nil), calls...)
	}
}

func fault(code, description string) string {
	return `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail><UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>` + code + `</errorCode><errorDescription>` + description + `</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`
}

const testURI = "x-rincon-mp3radio://10.0.0.7:8000/stream.mp3"

func play(t *testing.T, srv *httptest.Server) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return playOnSonos(ctx, srv.Client(), srv.URL, testURI, "soundscape")
}

func TestPlayOnSonos(t *testing.T) {
	srv, calls := fakeSonos(t, nil)
	if err := play(t, srv); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 2 {
		t.Fatalf("%d calls, want SetAVTransportURI then Play", len(got))
	}
	for i, action := range []string{"SetAVTransportURI", "Play"} {
		c := got[i]
		if c.path != "/MediaRenderer/AVTransport/Control" {
			t.Errorf("%s went to %s", action, c.path)
		}
		if want := `"urn:schemas-upnp-org:service:AVTransport:1#` + action + `"`; c.action != want {
			t.Errorf("call %d: SOAPACTION %s, want %s", i, c.action, want)
		}
		if c.contentType != `text/xml; charset="utf-8"` {
			t.Errorf("%s: Content-Type %s", action, c.contentType)
		}
	}

	var set struct {
		InstanceID         string `xml:"Body>SetAVTransportURI>InstanceID"`
		CurrentURI         string `xml:"Body>SetAVTransportURI>CurrentURI"`
		CurrentURIMetaData string `xml:"Body>SetAVTransportURI>CurrentURIMetaData"`
	}
	if err := xml.Unmarshal(got[0].body, &set); err != nil {
		t.Fatalf("SetAVTransportURI's body: %v\n%s", err, got[0].body)
	}
	if set.InstanceID != "0" || set.CurrentURI != testURI {
		t.Errorf("SetAVTransportURI: InstanceID %q, CurrentURI %q", set.InstanceID, set.CurrentURI)
	}
	var didl struct {
		XMLName xml.Name `xml:"DIDL-Lite"`
		Title   string   `xml:"item>title"`
		Class   string   `xml:"item>class"`
	}
	if err := xml.Unmarshal([]byte(set.CurrentURIMetaData), &didl); err != nil {
		t.Fatalf("CurrentURIMetaData: %v\n%s", err, set.CurrentURIMetaData)
	}
	if didl.Title != "soundscape" || didl.Class != "object.item.audioItem.audioBroadcast" {
		t.Errorf("DIDL-Lite title %q, class %q", didl.Title, didl.Class)
	}

	var p struct {
		InstanceID string `xml:"Body>Play>InstanceID"`
		Speed      string `xml:"Body>Play>Speed"`
	}
	if err := xml.Unmarshal(got[1].body, &p); err != nil {
		t.Fatalf("Play's body: %v\n%s", err, got[1].body)
	}
	if p.InstanceID != "0" || p.Speed != "1" {
		t.Errorf("Play: InstanceID %q, Speed %q", p.InstanceID, p.Speed)
	}
}

type reply = map[string]struct {
	status int
	body   string
}

func TestSonosFault(t *testing.T) {
	srv, calls := fakeSonos(t, reply{"SetAVTransportURI": {500, fault("800", "")}})
	err := play(t, srv)
	if err == nil || !strings.Contains(err.Error(), "800") || !strings.Contains(err.Error(), "coordinator") {
		t.Errorf("error %v, want UPnP error 800 and the coordinator hint", err)
	}
	if n := len(calls()); n != 1 {
		t.Errorf("%d calls, want no Play after SetAVTransportURI failed", n)
	}
}

func TestSonosPlayFault(t *testing.T) {
	srv, _ := fakeSonos(t, reply{"Play": {500, fault("701", "Transition not available")}})
	err := play(t, srv)
	if err == nil || !strings.Contains(err.Error(), "Play") || !strings.Contains(err.Error(), "701") {
		t.Errorf("error %v, want one naming Play and 701", err)
	}
}

func TestSonosNotSOAP(t *testing.T) {
	srv, _ := fakeSonos(t, reply{"SetAVTransportURI": {500, "something broke"}})
	err := play(t, srv)
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("error %v, want one holding the status", err)
	}
}

func TestSonosUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := playOnSonos(ctx, http.DefaultClient, "http://"+addr, testURI, "soundscape"); err == nil {
		t.Error("playing on a speaker that isn't there succeeded")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v to fail", d)
	}
}
