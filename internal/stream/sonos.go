package stream

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// avTransport is the UPnP service a Sonos speaker plays through.
const avTransport = "urn:schemas-upnp-org:service:AVTransport:1"

// playOnSonos asks the Sonos speaker at base (http://IP:1400) to play uri
// as a radio station called title, as SoCo's play_uri does with
// force_radio. Only a group's coordinator takes the command.
func playOnSonos(ctx context.Context, client *http.Client, base, uri, title string) error {
	if err := callSonos(ctx, client, base, "SetAVTransportURI",
		"<InstanceID>0</InstanceID><CurrentURI>"+escape(uri)+"</CurrentURI><CurrentURIMetaData>"+escape(radioMetadata(title))+"</CurrentURIMetaData>"); err != nil {
		return err
	}
	return callSonos(ctx, client, base, "Play", "<InstanceID>0</InstanceID><Speed>1</Speed>")
}

// radioMetadata describes a radio station, as SoCo describes one to
// Sonos.
func radioMetadata(title string) string {
	return `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">` +
		`<item id="R:0/0/0" parentID="R:0/0" restricted="true">` +
		`<dc:title>` + escape(title) + `</dc:title>` +
		`<upnp:class>object.item.audioItem.audioBroadcast</upnp:class>` +
		`<desc id="cdudn" nameSpace="urn:schemas-rinconnetworks-com:metadata-1-0/">SA_RINCON65031_</desc>` +
		`</item></DIDL-Lite>`
}

func escape(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// callSonos sends one AVTransport action, with args as its XML.
func callSonos(ctx context.Context, client *http.Client, base, action, args string) error {
	body := `<?xml version="1.0" encoding="utf-8"?>` +
		`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">` +
		`<s:Body><u:` + action + ` xmlns:u="` + avTransport + `">` + args + `</u:` + action + `></s:Body></s:Envelope>`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/MediaRenderer/AVTransport/Control", strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header["SOAPACTION"] = []string{`"` + avTransport + "#" + action + `"`}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode == http.StatusOK {
		return nil
	}

	var f struct {
		Code        string `xml:"Body>Fault>detail>UPnPError>errorCode"`
		Description string `xml:"Body>Fault>detail>UPnPError>errorDescription"`
	}
	if xml.Unmarshal(bytes.TrimSpace(reply), &f) != nil || f.Code == "" {
		return fmt.Errorf("%s: the speaker answered %s", action, resp.Status)
	}
	msg := fmt.Sprintf("%s: UPnP error %s", action, f.Code)
	if f.Description != "" {
		msg += " (" + f.Description + ")"
	}
	if hint, ok := faultHints[f.Code]; ok {
		msg += ": " + hint
	}
	return fmt.Errorf("%s", msg)
}

// faultHints say what Sonos's commonest UPnP errors usually mean.
var faultHints = map[string]string{
	"701": "the speaker can't start playing now",
	"714": "the speaker won't play the stream's type",
	"800": "the speaker is grouped and isn't the group's coordinator: give the IP of the speaker that leads the group",
}
