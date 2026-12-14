// Package browserbridge connects aos to a Chromium browser through the aos
// browser extension and native messaging (ADR 0005).
//
// The browser starts aos itself as the native messaging host when the
// extension connects: `aos chrome-extension://<id>/`. That process (RunHost)
// keeps the browser's stdin/stdout pipe and listens on a local socket, one per
// connected browser profile, under SocketDir. `aos browser <verb>` dials the
// socket (Call), and the host relays the request to the extension and the
// answer back.
package browserbridge

import (
	"embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// HostName is the native messaging host's name, as the extension asks for it.
	HostName = "com.muthuishere.aos"
	// ExtensionID is fixed by the public key in extension/manifest.json, so an
	// unpacked copy loaded in any browser has this id and the host manifest can
	// allow only it.
	ExtensionID = "meklcbamophjdgjcdkafekjdmhkgiegk"
	// ExtensionVersion is extension/manifest.json's version (a test keeps them
	// equal). Bump both when the extension changes.
	ExtensionVersion = "1.0.0"

	// maxToBrowser is Chrome's limit on one message from the host.
	maxToBrowser = 1 << 20
	// maxFromBrowser bounds what we accept (Chrome's own limit is 64 MiB).
	maxFromBrowser = 64 << 20
)

// Origin is the extension origin the host manifest allows, and the argument
// the browser starts the host with.
func Origin() string { return "chrome-extension://" + ExtensionID + "/" }

// IsHostLaunch reports whether args (os.Args[1:]) are a browser starting aos
// as its native messaging host.
func IsHostLaunch(args []string) bool {
	return len(args) > 0 && strings.HasPrefix(args[0], "chrome-extension://")
}

//go:embed extension
var extensionFS embed.FS

// ExtensionFiles is the extension's source, as shipped in this binary.
func ExtensionFiles() fs.FS {
	sub, _ := fs.Sub(extensionFS, "extension")
	return sub
}

// WriteExtension writes the extension into dir, replacing what is there.
func WriteExtension(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return fs.WalkDir(ExtensionFiles(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(ExtensionFiles(), p)
		if err != nil {
			return err
		}
		dst := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
}

// readMessage reads one native message: a 32-bit length in native byte order
// (little-endian on every platform aos ships for), then that much JSON.
func readMessage(r io.Reader) ([]byte, error) {
	var n uint32
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return nil, err
	}
	if n > maxFromBrowser {
		return nil, fmt.Errorf("native message of %d bytes is too big", n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	return b, nil
}

// writeMessage writes one native message.
func writeMessage(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > maxToBrowser {
		return errors.New("request is over the browser's 1 MB message limit (put large scripts in a smaller form)")
	}
	buf := make([]byte, 4+len(b))
	binary.LittleEndian.PutUint32(buf, uint32(len(b)))
	copy(buf[4:], b)
	_, err = w.Write(buf)
	return err
}
