package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"rsc.io/qr"

	"github.com/puzed/cli/internal/apiclient"
	"github.com/puzed/cli/internal/wireguard"
)

// Kinds of private network member.
const (
	kindWorker = "worker"
	kindDevice = "device"
)

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// puzed network. Device keys are generated here and the private
// key goes only into the file the operator names; the API gets the public key.

const networkUsage = "usage: puzed network status | devices ls | devices add <name> [--out FILE] [--qr] | devices config <name> --key-file FILE | devices revoke <name>"

func (a *app) network(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usagef(networkUsage)
	}
	switch args[0] {
	case "status":
		return a.networkStatus(ctx, args[1:])
	case "devices", "device":
		if len(args) < 2 {
			return usagef(networkUsage)
		}
		switch args[1] {
		case "ls", "list":
			return a.networkDevices(ctx, args[2:])
		case "add":
			return a.networkDeviceAdd(ctx, args[2:])
		case "config":
			return a.networkDeviceConfig(ctx, args[2:])
		case "revoke", "rm":
			return a.networkDeviceRevoke(ctx, args[2:])
		}
	case "-h", "--help", "help":
		fmt.Fprintln(a.env.Stdout, networkUsage)
		return nil
	}
	return usagef(networkUsage)
}

func (a *app) privateNetwork(ctx context.Context, client *apiclient.Client) (apiclient.PrivateNetwork, error) {
	out, err := client.GetPrivateNetwork(ctx)
	if err != nil {
		return apiclient.PrivateNetwork{}, err
	}
	return out.PrivateNetwork, nil
}

func (a *app) networkStatus(ctx context.Context, args []string) error {
	cmd := a.newCommand("network status", "puzed network status [--output json]", true)
	if _, err := cmd.parse(args, 0); err != nil {
		return err
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	network, err := a.privateNetwork(ctx, s.client)
	if err != nil {
		return err
	}
	if cmd.json() {
		return writeJSON(a.env.Stdout, network)
	}
	if !network.Exists {
		fmt.Fprintln(a.env.Stdout, "The private network is not enabled.")
		return nil
	}
	state := "enabled"
	if !network.Enabled {
		state = "disabled"
	}
	relay := "none"
	for _, m := range network.Members {
		if m.Relay {
			relay = m.Name
		}
	}
	fmt.Fprintf(a.env.Stdout, "Private network %s: %s, port %d/udp, names under %s, relay %s, version %d\n\n", state, network.CIDR, network.ListenPort, network.DNSSuffix, relay, network.Version)
	w := table(a.env.Stdout)
	fmt.Fprintln(w, "WORKER\tADDRESS\tENDPOINT\tSTATE\tAPPLIED\tROUTES")
	for _, m := range network.Members {
		if m.Kind != kindWorker {
			continue
		}
		stateText, applied := "pending", int64(0)
		if m.Status != nil {
			stateText, applied = m.Status.State, m.Status.AppliedVersion
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\n", m.Name, m.Address, dash(str(m.Endpoint)), stateText, applied, dash(strings.Join(m.Routes, ",")))
	}
	return w.Flush()
}

func devicesOf(network apiclient.PrivateNetwork) []apiclient.PrivateNetworkMember {
	var out []apiclient.PrivateNetworkMember
	for _, m := range network.Members {
		if m.Kind == kindDevice {
			out = append(out, m)
		}
	}
	return out
}

func (a *app) networkDevices(ctx context.Context, args []string) error {
	cmd := a.newCommand("network devices ls", "puzed network devices ls [--output json]", true)
	if _, err := cmd.parse(args, 0); err != nil {
		return err
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	network, err := a.privateNetwork(ctx, s.client)
	if err != nil {
		return err
	}
	devices := devicesOf(network)
	if cmd.json() {
		if devices == nil {
			devices = []apiclient.PrivateNetworkMember{}
		}
		return writeJSON(a.env.Stdout, devices)
	}
	w := table(a.env.Stdout)
	fmt.Fprintln(w, "NAME\tADDRESS\tLAST HANDSHAKE\tKEY")
	for _, d := range devices {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", d.Name, d.Address, dash(str(d.LastHandshake)), str(d.KeyFingerprint))
	}
	return w.Flush()
}

func (a *app) findDevice(ctx context.Context, client *apiclient.Client, name string) (apiclient.PrivateNetworkMember, error) {
	network, err := a.privateNetwork(ctx, client)
	if err != nil {
		return apiclient.PrivateNetworkMember{}, err
	}
	for _, d := range devicesOf(network) {
		if d.Name == name || d.ID == name {
			return d, nil
		}
	}
	return apiclient.PrivateNetworkMember{}, fmt.Errorf("no device named %q", name)
}

// writeNewFile creates path 0600 and refuses to overwrite.
func writeNewFile(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s exists; it is never overwritten", path)
		}
		return err
	}
	if _, err := io.WriteString(f, content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (a *app) networkDeviceAdd(ctx context.Context, args []string) error {
	cmd := a.newCommand("network devices add", "puzed network devices add <name> [--out FILE] [--qr]", false)
	out := cmd.fs.String("out", "", "where to write the configuration with its private key (default <name>.conf)")
	withQR := cmd.fs.Bool("qr", false, "also print the configuration as a QR code for a phone's WireGuard app")
	positional, err := cmd.parse(args, 1)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usagef("usage: puzed network devices add <name> [--out FILE] [--qr]")
	}
	name := strings.ToLower(positional[0])
	if !dnsLabel.MatchString(name) {
		return usagef("a device name is a DNS label: lower-case letters, digits and hyphens")
	}
	path := *out
	if path == "" {
		path = name + ".conf"
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s exists; it is never overwritten", path)
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	private, public, err := wireguard.GenerateKey()
	if err != nil {
		return err
	}
	created, err := s.client.CreatePrivateNetworkMember(ctx, apiclient.CreatePrivateNetworkMemberRequest{Kind: kindDevice, Name: &name, PublicKey: &public})
	if err != nil {
		return err
	}
	config := wireguard.FillPrivateKey(str(created.Config), private)
	if err := writeNewFile(path, config); err != nil {
		return fmt.Errorf("%w; the device was added, so revoke it with `puzed network devices revoke %s` and add it again", err, name)
	}
	fmt.Fprintf(a.env.Stdout, "Added %s at %s. Its configuration, with its private key, is in %s; the key is kept nowhere else.\n", name, created.Member.Address, path)
	fmt.Fprintf(a.env.Stdout, "On Linux or macOS: sudo wg-quick up %s. On a phone or desktop app: import the file", path)
	if *withQR {
		fmt.Fprintln(a.env.Stdout, " or scan:")
		return printQR(a.env.Stdout, config)
	}
	fmt.Fprintln(a.env.Stdout, ".")
	return nil
}

func (a *app) networkDeviceConfig(ctx context.Context, args []string) error {
	cmd := a.newCommand("network devices config", "puzed network devices config <name> --key-file FILE", false)
	keyFile := cmd.fs.String("key-file", "", "an earlier configuration of the device, or its private key")
	positional, err := cmd.parse(args, 1)
	if err != nil {
		return err
	}
	if len(positional) != 1 || *keyFile == "" {
		return usagef("usage: puzed network devices config <name> --key-file FILE")
	}
	raw, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	private, err := wireguard.PrivateKeyFromConfig(string(raw))
	if err != nil {
		return fmt.Errorf("%s holds no private key", *keyFile)
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	device, err := a.findDevice(ctx, s.client, positional[0])
	if err != nil {
		return err
	}
	public, _ := wireguard.PublicKeyOf(private)
	if public != str(device.PublicKey) {
		return fmt.Errorf("the key in %s is not %s's key", *keyFile, device.Name)
	}
	config, err := s.client.GetPrivateNetworkDeviceConfig(ctx, device.ID)
	if err != nil {
		return err
	}
	_, err = io.WriteString(a.env.Stdout, wireguard.FillPrivateKey(config.Config, private))
	return err
}

func (a *app) networkDeviceRevoke(ctx context.Context, args []string) error {
	cmd := a.newCommand("network devices revoke", "puzed network devices revoke <name>", false)
	positional, err := cmd.parse(args, 1)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usagef("usage: puzed network devices revoke <name>")
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	device, err := a.findDevice(ctx, s.client, positional[0])
	if err != nil {
		return err
	}
	removed, err := s.client.DeletePrivateNetworkMember(ctx, device.ID)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stdout, "Revoked %s. Every worker drops it once it has applied version %d (puzed network status).\n", device.Name, removed.Version)
	return nil
}

// printQR draws the code with half blocks, two modules per character, with a quiet zone.
func printQR(w io.Writer, text string) error {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return err
	}
	const quiet = 2
	size := code.Size
	dark := func(x, y int) bool {
		if x < 0 || y < 0 || x >= size || y >= size {
			return false
		}
		return code.Black(x, y)
	}
	var b strings.Builder
	for y := -quiet; y < size+quiet; y += 2 {
		for x := -quiet; x < size+quiet; x++ {
			top, bottom := dark(x, y), dark(x, y+1)
			switch {
			case top && bottom:
				b.WriteString(" ")
			case top:
				b.WriteString("▄")
			case bottom:
				b.WriteString("▀")
			default:
				b.WriteString("█")
			}
		}
		b.WriteString("\n")
	}
	_, err = io.WriteString(w, b.String())
	return err
}
