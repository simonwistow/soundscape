// Package hue talks to a Philips Hue bridge: pairing, listing its lights,
// and two lights drivers. "hue" sets lights over the CLIP v2 REST API and
// lets each bulb fade to its new colour itself, for slow ambient changes.
// "hue-entertainment" streams colours to an entertainment area over DTLS
// many times a second, fast enough to flash in time with sounds.
package hue

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Credentials are what it takes to talk to a bridge.
type Credentials struct {
	Bridge     string // host or IP (and :port, for tests)
	AppKey     string // the hue-application-key, from pairing
	ClientKey  string // hex PSK for entertainment streaming, from pairing
	CertSHA256 string // the bridge certificate's fingerprint, pinned at pairing
}

// DefaultCredentialsFile is where credentials are kept unless
// $HUE_CREDENTIALS says otherwise.
const DefaultCredentialsFile = "secrets/credentials"

// CredentialsFile returns the credentials file to use.
func CredentialsFile() string {
	if f := os.Getenv("HUE_CREDENTIALS"); f != "" {
		return f
	}
	return DefaultCredentialsFile
}

// LoadCredentials reads KEY=value lines from the credentials file, if
// there is one; $HUE_BRIDGE, $HUE_APP_KEY, $HUE_CLIENT_KEY and
// $HUE_CERT_SHA256 override it.
func LoadCredentials() (Credentials, error) {
	vals, err := readKeyValues(CredentialsFile())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Credentials{}, err
	}
	get := func(k string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return vals[k]
	}
	return Credentials{
		Bridge:     get("HUE_BRIDGE"),
		AppKey:     get("HUE_APP_KEY"),
		ClientKey:  get("HUE_CLIENT_KEY"),
		CertSHA256: get("HUE_CERT_SHA256"),
	}, nil
}

func readKeyValues(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		vals[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return vals, sc.Err()
}

// SaveCredentials sets keys in the credentials file, keeping its other
// lines, and makes it readable by its owner only.
func SaveCredentials(path string, set map[string]string) error {
	var lines []string
	if b, err := os.ReadFile(path); err == nil {
		lines = strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	done := map[string]bool{}
	for i, line := range lines {
		k, _, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if v, want := set[k]; ok && want {
			lines[i] = k + "=" + v
			done[k] = true
		}
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if !done[k] {
			lines = append(lines, k+"="+set[k])
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// Client is a CLIP v2 client for one bridge.
type Client struct {
	creds Credentials
	http  *http.Client
}

var warnUnpinned sync.Once

// NewClient returns a client for the bridge creds names. The bridge's
// certificate is self-signed, so rather than the usual checks it's
// matched against the fingerprint saved when pairing, when there is one.
func NewClient(creds Credentials) (*Client, error) {
	if creds.Bridge == "" {
		return nil, fmt.Errorf("no Hue bridge: set HUE_BRIDGE in %s or the environment (soundscape hue pair sets it up)", CredentialsFile())
	}
	if creds.AppKey == "" {
		return nil, fmt.Errorf("no Hue application key: run soundscape hue pair, or set HUE_APP_KEY")
	}
	return &Client{creds: creds, http: &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsConfig(creds.CertSHA256)},
	}}, nil
}

// tlsConfig checks the bridge's certificate against pin, a SHA-256
// fingerprint in hex; with no pin, it accepts any (once warning so).
func tlsConfig(pin string) *tls.Config {
	return &tls.Config{
		InsecureSkipVerify: true, // replaced by the pin check below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if pin == "" {
				warnUnpinned.Do(func() {
					log.Printf("hue: the bridge's certificate isn't pinned (no HUE_CERT_SHA256); soundscape hue pair --pin saves it")
				})
				return nil
			}
			if len(raw) == 0 {
				return fmt.Errorf("hue: the bridge sent no certificate")
			}
			if got := Fingerprint(raw[0]); !strings.EqualFold(got, pin) {
				return fmt.Errorf("hue: the bridge's certificate doesn't match HUE_CERT_SHA256 (has the bridge been replaced? soundscape hue pair --pin updates it)")
			}
			return nil
		},
	}
}

// Fingerprint is a DER certificate's SHA-256, in hex.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// BridgeFingerprint fetches the certificate the bridge presents, to pin.
func BridgeFingerprint(ctx context.Context, bridge string) (string, error) {
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}}
	addr := bridge
	if !strings.Contains(addr, ":") {
		addr += ":443"
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", fmt.Errorf("the bridge sent no certificate")
	}
	return Fingerprint(certs[0].Raw), nil
}

// apiError is a CLIP v2 error response.
type apiResponse struct {
	Errors []struct {
		Description string `json:"description"`
	} `json:"errors"`
	Data json.RawMessage `json:"data"`
}

func (c *Client) do(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+c.creds.Bridge+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("hue-application-key", c.creds.AppKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("hue: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("hue: %s %s: %w", method, path, err)
	}
	var r apiResponse
	_ = json.Unmarshal(b, &r)
	if resp.StatusCode != http.StatusOK || len(r.Errors) > 0 {
		msg := resp.Status
		if len(r.Errors) > 0 {
			var ds []string
			for _, e := range r.Errors {
				ds = append(ds, e.Description)
			}
			msg = strings.Join(ds, "; ")
		}
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
			msg += " (is HUE_APP_KEY right? soundscape hue pair makes a new one)"
		}
		return nil, &StatusError{Code: resp.StatusCode, Msg: fmt.Sprintf("hue: %s %s: %s", method, path, msg)}
	}
	return r.Data, nil
}

// StatusError is a bridge's refusal.
type StatusError struct {
	Code int
	Msg  string
}

func (e *StatusError) Error() string { return e.Msg }

// Ref points at another resource.
type Ref struct {
	RID   string `json:"rid"`
	RType string `json:"rtype"`
}

type XY struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Light is the part of a light resource soundscape uses.
type Light struct {
	ID       string `json:"id"`
	Owner    Ref    `json:"owner"`
	Metadata struct {
		Name      string `json:"name"`
		Archetype string `json:"archetype"`
	} `json:"metadata"`
	On struct {
		On bool `json:"on"`
	} `json:"on"`
	Dimming *struct {
		Brightness  float64 `json:"brightness"`
		MinDimLevel float64 `json:"min_dim_level"`
	} `json:"dimming"`
	Color *struct {
		XY    XY `json:"xy"`
		Gamut *struct {
			Red   XY `json:"red"`
			Green XY `json:"green"`
			Blue  XY `json:"blue"`
		} `json:"gamut"`
		GamutType string `json:"gamut_type"`
	} `json:"color"`
	// Gradient is set for a light, such as a Signe, that can show a
	// gradient of colours along it.
	Gradient *struct {
		PointsCapable int      `json:"points_capable"`
		ModeValues    []string `json:"mode_values"`
	} `json:"gradient"`
}

// Gamut is the light's colour gamut; gamut C when it doesn't say.
func (l Light) Gamut() Gamut {
	if l.Color != nil && l.Color.Gamut != nil {
		g := l.Color.Gamut
		return Gamut{g.Red, g.Green, g.Blue}
	}
	return GamutC
}

// Lights lists the bridge's lights.
func (c *Client) Lights(ctx context.Context) ([]Light, error) {
	var ls []Light
	return ls, c.get(ctx, "light", &ls)
}

// Group is a room or a zone.
type Group struct {
	ID       string `json:"id"`
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Children []Ref `json:"children"`
}

// Rooms and Zones list the bridge's rooms and zones.
func (c *Client) Rooms(ctx context.Context) ([]Group, error) {
	var gs []Group
	return gs, c.get(ctx, "room", &gs)
}

func (c *Client) Zones(ctx context.Context) ([]Group, error) {
	var gs []Group
	return gs, c.get(ctx, "zone", &gs)
}

// Entertainment is an entertainment service: a light's (or other
// device's) part in streaming.
type Entertainment struct {
	ID    string `json:"id"`
	Owner Ref    `json:"owner"`
}

func (c *Client) Entertainments(ctx context.Context) ([]Entertainment, error) {
	var es []Entertainment
	return es, c.get(ctx, "entertainment", &es)
}

// EntertainmentConfig is an entertainment area: lights arranged into
// numbered channels that a stream sets the colour of.
type EntertainmentConfig struct {
	ID       string `json:"id"`
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Status   string `json:"status"`
	Channels []struct {
		ChannelID int `json:"channel_id"`
		Members   []struct {
			Service Ref `json:"service"`
			Index   int `json:"index"`
		} `json:"members"`
	} `json:"channels"`
	LightServices []Ref `json:"light_services"`
}

func (c *Client) EntertainmentConfigs(ctx context.Context) ([]EntertainmentConfig, error) {
	var es []EntertainmentConfig
	return es, c.get(ctx, "entertainment_configuration", &es)
}

func (c *Client) get(ctx context.Context, resource string, out any) error {
	data, err := c.do(ctx, http.MethodGet, "/clip/v2/resource/"+resource, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// put changes a resource.
func (c *Client) put(ctx context.Context, resource, id string, body any) error {
	_, err := c.do(ctx, http.MethodPut, "/clip/v2/resource/"+resource+"/"+id, body)
	return err
}

// ErrLinkButton is what Pair returns until the bridge's button is pressed.
var ErrLinkButton = errors.New("press the round link button on top of the Hue bridge")

// Pair asks the bridge for an application key and an entertainment client
// key. It fails with ErrLinkButton unless the bridge's link button was
// pressed in the last 30 seconds, so callers retry until it has been.
func Pair(ctx context.Context, bridge, deviceType string) (appKey, clientKey string, err error) {
	body, _ := json.Marshal(map[string]any{"devicetype": deviceType, "generateclientkey": true})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+bridge+"/api", bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	resp, err := hc.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	var out []struct {
		Success *struct {
			Username  string `json:"username"`
			ClientKey string `json:"clientkey"`
		} `json:"success"`
		Error *struct {
			Type        int    `json:"type"`
			Description string `json:"description"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", fmt.Errorf("pairing: %v", err)
	}
	if len(out) == 0 {
		return "", "", fmt.Errorf("pairing: empty reply")
	}
	switch {
	case out[0].Success != nil:
		return out[0].Success.Username, out[0].Success.ClientKey, nil
	case out[0].Error != nil && out[0].Error.Type == 101:
		return "", "", ErrLinkButton
	case out[0].Error != nil:
		return "", "", fmt.Errorf("pairing: %s", out[0].Error.Description)
	}
	return "", "", fmt.Errorf("pairing: unexpected reply")
}

// findLight finds a light by name or id.
func findLight(lights []Light, nameOrID string) (Light, error) {
	var names []string
	for _, l := range lights {
		if l.ID == nameOrID || strings.EqualFold(l.Metadata.Name, nameOrID) {
			return l, nil
		}
		names = append(names, l.Metadata.Name)
	}
	slices.Sort(names)
	return Light{}, fmt.Errorf("no light %q on the bridge (it has %s; soundscape hue list shows them)", nameOrID, quoteAll(names))
}

func quoteAll(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, ", ")
}
