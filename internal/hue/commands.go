package hue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/simonwistow/soundscape/internal/cli"
)

func init() {
	cli.Register(cli.Command{
		Group: "hue", Name: "pair", Args: "[--bridge IP] [--pin] [--force] [--wait 2m] [--credentials FILE]",
		Summary: "pair with a Hue bridge (press its button) and save its keys to secrets/credentials",
		Run:     runPair,
	})
	cli.Register(cli.Command{
		Group: "hue", Name: "list",
		Summary: "list the Hue bridge's lights, rooms, zones and entertainment areas, for a lights file",
		Run:     runList,
	})
}

// runPair implements `soundscape hue pair`: get an application key and
// an entertainment client key from a Hue bridge, and save them.
func runPair(args []string) error {
	fs := cli.FlagSet("hue pair")
	path := fs.String("credentials", CredentialsFile(), "the file to save the bridge and keys in (also $HUE_CREDENTIALS)")
	bridge := fs.String("bridge", "", "the bridge's IP address (default: HUE_BRIDGE from the credentials file; the Hue app shows it under Settings > My Hue System)")
	pinOnly := fs.Bool("pin", false, "only save the bridge's certificate fingerprint, which soundscape then checks every connection against")
	force := fs.Bool("force", false, "pair again even though the file already has a key")
	wait := fs.Duration("wait", 2*time.Minute, "how long to wait for the link button")
	if err := cli.Parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usage("soundscape hue pair takes no arguments, only flags")
	}

	creds, err := LoadCredentials()
	if err != nil {
		return err
	}
	if *bridge == "" {
		*bridge = creds.Bridge
	}
	if *bridge == "" {
		return fmt.Errorf("give the bridge's address with --bridge (the Hue app shows it under Settings > My Hue System > your bridge)")
	}

	ctx := context.Background()
	fp, err := BridgeFingerprint(ctx, *bridge)
	if err != nil {
		return fmt.Errorf("can't reach a Hue bridge at %s: %v", *bridge, err)
	}
	save := map[string]string{"HUE_BRIDGE": *bridge, "HUE_CERT_SHA256": fp}

	if !*pinOnly {
		if creds.AppKey != "" && !*force {
			return fmt.Errorf("%s already has a key (HUE_APP_KEY); --force pairs again, or --pin just saves the bridge's certificate", *path)
		}
		fmt.Printf("Press the round link button on top of the Hue bridge at %s (waiting up to %v)...\n", *bridge, *wait)
		deadline := time.Now().Add(*wait)
		for {
			appKey, clientKey, err := Pair(ctx, *bridge, "soundscape#"+hostname())
			if err == nil {
				save["HUE_APP_KEY"], save["HUE_CLIENT_KEY"] = appKey, clientKey
				break
			}
			if !errors.Is(err, ErrLinkButton) {
				return err
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("the link button wasn't pressed within %v", *wait)
			}
			time.Sleep(2 * time.Second)
		}
	}

	if err := SaveCredentials(*path, save); err != nil {
		return fmt.Errorf("saving %s: %v", *path, err)
	}
	if *pinOnly {
		fmt.Printf("Saved the bridge's certificate fingerprint to %s.\n", *path)
		return nil
	}
	fmt.Printf("Paired. Saved the bridge, its certificate fingerprint and the keys to %s (readable only by you).\n", *path)
	fmt.Println("soundscape hue list shows its lights.")
	return nil
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "soundscape"
	}
	h, _, _ = strings.Cut(h, ".")
	if len(h) > 19 {
		h = h[:19]
	}
	return h
}

// runList implements `soundscape hue list`: what's on the bridge,
// for filling in a lights file.
func runList(args []string) error {
	if len(args) != 0 {
		return cli.Usage("soundscape hue list takes no arguments")
	}
	creds, err := LoadCredentials()
	if err != nil {
		return err
	}
	c, err := NewClient(creds)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	ls, err := c.Lights(ctx)
	if err != nil {
		return err
	}
	ents, err := c.Entertainments(ctx)
	if err != nil {
		return err
	}
	rooms, err := c.Rooms(ctx)
	if err != nil {
		return err
	}
	zones, err := c.Zones(ctx)
	if err != nil {
		return err
	}
	areas, err := c.EntertainmentConfigs(ctx)
	if err != nil {
		return err
	}

	// Rooms hold devices, zones hold lights, and entertainment areas
	// entertainment services; all lead to a light's name.
	byDevice, byLight := map[string]string{}, map[string]string{}
	for _, l := range ls {
		byDevice[l.Owner.RID] = l.Metadata.Name
		byLight[l.ID] = l.Metadata.Name
	}
	byService := map[string]string{}
	for _, e := range ents {
		byService[e.ID] = byDevice[e.Owner.RID]
	}

	slices.SortFunc(ls, func(a, b Light) int { return strings.Compare(a.Metadata.Name, b.Metadata.Name) })
	fmt.Println("Lights (for a hue fixture's light:)")
	for _, l := range ls {
		kind := "white"
		if l.Color != nil {
			kind = "colour"
			if l.Color.GamutType != "" {
				kind += ", gamut " + l.Color.GamutType
			}
		} else if l.Dimming == nil {
			kind = "on/off only"
		}
		state := "off"
		if l.On.On {
			state = "on"
		}
		fmt.Printf("  %-24q %s, %s  (%s)\n", l.Metadata.Name, kind, state, l.ID)
	}

	names := func(refs []Ref, lookup ...map[string]string) string {
		var out []string
		for _, r := range refs {
			for _, m := range lookup {
				if n, ok := m[r.RID]; ok && !slices.Contains(out, n) {
					out = append(out, n)
				}
			}
		}
		if len(out) == 0 {
			return "(no lights)"
		}
		return strings.Join(out, ", ")
	}
	for _, g := range []struct {
		title  string
		groups []Group
	}{{"Rooms", rooms}, {"Zones", zones}} {
		if len(g.groups) == 0 {
			continue
		}
		fmt.Println("\n" + g.title)
		for _, r := range g.groups {
			fmt.Printf("  %-24q %s\n", r.Metadata.Name, names(r.Children, byDevice, byLight))
		}
	}

	fmt.Println("\nEntertainment areas (for a hue-entertainment fixture's area:)")
	if len(areas) == 0 {
		fmt.Println("  none: make one in the Hue app (Settings > Entertainment areas)")
	}
	for _, a := range areas {
		fmt.Printf("  %-24q %s\n", a.Metadata.Name, a.Status)
		for _, ch := range a.Channels {
			var refs []Ref
			for _, m := range ch.Members {
				refs = append(refs, m.Service)
			}
			fmt.Printf("      channel %d: %s\n", ch.ChannelID, names(refs, byService))
		}
	}
	return nil
}
