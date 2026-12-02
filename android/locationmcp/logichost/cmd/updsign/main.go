// updsign: keygen | sign | verify | manifest. Used by scripts/publish-artifacts.sh; never shipped in the APK.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/deemwar/locationmcp/logichost/updsign"
)

func die(err error) { fmt.Fprintln(os.Stderr, "updsign:", err); os.Exit(1) }

func main() {
	if len(os.Args) < 2 {
		die(fmt.Errorf("usage: updsign keygen|sign|verify|manifest"))
	}
	cmd, args := os.Args[1], os.Args[2:]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	switch cmd {
	case "keygen": // prints the public key (base64 SPKI) on stdout, writes the private key to --out
		out := fs.String("out", "", "private key PEM path")
		fs.Parse(args)
		pub, err := updsign.GenerateKey(*out)
		if err != nil {
			die(err)
		}
		fmt.Println(pub)
	case "sign":
		key, in, out := fs.String("key", "", "private key PEM"), fs.String("in", "", "file to sign"), fs.String("out", "", "signature file")
		fs.Parse(args)
		b, err := os.ReadFile(*in)
		if err != nil {
			die(err)
		}
		sig, err := updsign.Sign(*key, b)
		if err != nil {
			die(err)
		}
		die2(os.WriteFile(*out, []byte(sig+"\n"), 0o644))
	case "verify":
		pub, in, sig := fs.String("pub", "", "comma separated base64 SPKI keys"), fs.String("in", "", "file"), fs.String("sig", "", "signature file")
		fs.Parse(args)
		b, _ := os.ReadFile(*in)
		s, _ := os.ReadFile(*sig)
		if err := updsign.Verify(strings.Split(*pub, ","), b, string(s)); err != nil {
			die(err)
		}
		fmt.Println("ok")
	case "manifest":
		var ui, logic, channel, notes string
		var seq int64
		var minHost int
		fs.StringVar(&ui, "ui", "", "ui.zip:version:code")
		fs.StringVar(&logic, "logic", "", "logic.wasm:version:code")
		fs.StringVar(&channel, "channel", "stable", "channel")
		fs.StringVar(&notes, "notes", "", "release notes")
		fs.Int64Var(&seq, "seq", 0, "monotonic sequence")
		fs.IntVar(&minHost, "min-host-api", 1, "oldest host bridge API this release needs")
		out := fs.String("out", "", "manifest.json path")
		fs.Parse(args)
		var arts []updsign.Artifact
		for kind, spec := range map[string]string{"ui": ui, "logic": logic} {
			if spec == "" {
				continue
			}
			a, err := updsign.ArtifactFromFile(kind, spec)
			if err != nil {
				die(err)
			}
			a.MinHostAPI = minHost
			arts = append(arts, a)
		}
		if seq < 1 || len(arts) == 0 {
			die(fmt.Errorf("--seq >= 1 and at least one of --ui/--logic are required"))
		}
		if arts[0].Kind == "logic" && len(arts) == 2 {
			arts[0], arts[1] = arts[1], arts[0] // stable order: ui, logic
		}
		b, err := updsign.NewManifest(channel, seq, minHost, notes, arts)
		if err != nil {
			die(err)
		}
		die2(os.WriteFile(*out, append(b, '\n'), 0o644))
	default:
		die(fmt.Errorf("unknown command %q", cmd))
	}
}

func die2(err error) {
	if err != nil {
		die(err)
	}
}
