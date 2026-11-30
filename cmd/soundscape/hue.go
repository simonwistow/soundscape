package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/simonwistow/soundscape/internal/hue"
)

// runHuePair implements `soundscape hue-pair`: get an application key and
// an entertainment client key from a Hue bridge, and save them.
func runHuePair(args []string) {
	fs := flag.NewFlagSet("hue-pair", flag.ExitOnError)
	path := fs.String("credentials", hue.CredentialsFile(), "the file to save the bridge and keys in (also $HUE_CREDENTIALS)")
	bridge := fs.String("bridge", "", "the bridge's IP address (default: HUE_BRIDGE from the credentials file; the Hue app shows it under Settings > My Hue System)")
	pinOnly := fs.Bool("pin", false, "only save the bridge's certificate fingerprint, which soundscape then checks every connection against")
	force := fs.Bool("force", false, "pair again even though the file already has a key")
	wait := fs.Duration("wait", 2*time.Minute, "how long to wait for the link button")
	fs.Parse(args)

	creds, err := hue.LoadCredentials()
	if err != nil {
		fatalf("%v", err)
	}
	if *bridge == "" {
		*bridge = creds.Bridge
	}
	if *bridge == "" {
		fatalf("give the bridge's address with --bridge (the Hue app shows it under Settings > My Hue System > your bridge)")
	}

	ctx := context.Background()
	fp, err := hue.BridgeFingerprint(ctx, *bridge)
	if err != nil {
		fatalf("can't reach a Hue bridge at %s: %v", *bridge, err)
	}
	save := map[string]string{"HUE_BRIDGE": *bridge, "HUE_CERT_SHA256": fp}

	if !*pinOnly {
		if creds.AppKey != "" && !*force {
			fatalf("%s already has a key (HUE_APP_KEY); --force pairs again, or --pin just saves the bridge's certificate", *path)
		}
		fmt.Printf("Press the round link button on top of the Hue bridge at %s (waiting up to %v)...\n", *bridge, *wait)
		deadline := time.Now().Add(*wait)
		for {
			appKey, clientKey, err := hue.Pair(ctx, *bridge, "soundscape#"+hostname())
			if err == nil {
				save["HUE_APP_KEY"], save["HUE_CLIENT_KEY"] = appKey, clientKey
				break
			}
			if !errors.Is(err, hue.ErrLinkButton) {
				fatalf("%v", err)
			}
			if time.Now().After(deadline) {
				fatalf("the link button wasn't pressed within %v", *wait)
			}
			time.Sleep(2 * time.Second)
		}
	}

	if err := hue.SaveCredentials(*path, save); err != nil {
		fatalf("saving %s: %v", *path, err)
	}
	if *pinOnly {
		fmt.Printf("Saved the bridge's certificate fingerprint to %s.\n", *path)
		return
	}
	fmt.Printf("Paired. Saved the bridge, its certificate fingerprint and the keys to %s (readable only by you).\n", *path)
	fmt.Println("soundscape lights-list shows its lights.")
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

// runLightsList implements `soundscape lights-list`: what's on the bridge,
// for filling in a lights file.
func runLightsList() {
	creds, err := hue.LoadCredentials()
	if err != nil {
		fatalf("%v", err)
	}
	c, err := hue.NewClient(creds)
	if err != nil {
		fatalf("%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	ls, err := c.Lights(ctx)
	if err != nil {
		fatalf("%v", err)
	}
	ents, err := c.Entertainments(ctx)
	if err != nil {
		fatalf("%v", err)
	}
	rooms, err := c.Rooms(ctx)
	if err != nil {
		fatalf("%v", err)
	}
	zones, err := c.Zones(ctx)
	if err != nil {
		fatalf("%v", err)
	}
	areas, err := c.EntertainmentConfigs(ctx)
	if err != nil {
		fatalf("%v", err)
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

	slices.SortFunc(ls, func(a, b hue.Light) int { return strings.Compare(a.Metadata.Name, b.Metadata.Name) })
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

	names := func(refs []hue.Ref, lookup ...map[string]string) string {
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
		groups []hue.Group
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
			var refs []hue.Ref
			for _, m := range ch.Members {
				refs = append(refs, m.Service)
			}
			fmt.Printf("      channel %d: %s\n", ch.ChannelID, names(refs, byService))
		}
	}
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
