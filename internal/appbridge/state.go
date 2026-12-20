package appbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EnsureDir creates the state directory, for this user only.
func EnsureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// WriteFile replaces a file in one step, so a reader never sees half of it.
// Only this user can read it.
func WriteFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Windows refuses while somebody reads the old file, which takes no time.
	for try := 0; ; try++ {
		if err = os.Rename(tmp.Name(), path); err == nil || try == 10 {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Token returns the secret shared by the server, the CLI and the add-ons,
// creating it on first use.
func Token(dir string) (string, error) {
	path := filepath.Join(dir, "token")
	read := func() (string, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		token := strings.TrimSpace(string(data))
		if len(token) < 32 {
			return "", errors.New(path + " is damaged; delete it and run the command again")
		}
		return token, nil
	}
	token, err := read()
	if !errors.Is(err, os.ErrNotExist) {
		return token, err
	}
	if err := EnsureDir(dir); err != nil {
		return "", err
	}
	// Two first commands may get here together: the link is created by one
	// of them, and both use what it holds.
	tmp := path + "-" + NewID()
	if err := os.WriteFile(tmp, []byte(NewID()+NewID()+"\n"), 0o600); err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	if err := os.Link(tmp, path); err != nil && !errors.Is(err, os.ErrExist) {
		if err := os.Rename(tmp, path); err != nil { // no hard links here
			return "", err
		}
	}
	return read()
}

// Address is where the running server answers.
type Address struct {
	Port    int       `json:"port"`
	PID     int       `json:"pid"`
	Version string    `json:"version"`
	Started time.Time `json:"started"`
}

func addressPath(dir string) string { return filepath.Join(dir, "server.json") }

// WriteAddress records the running server.
func WriteAddress(dir string, a Address) error {
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return WriteFile(addressPath(dir), data)
}

func readAddress(dir string) (Address, bool) {
	var a Address
	data, err := os.ReadFile(addressPath(dir))
	if err != nil || json.Unmarshal(data, &a) != nil || a.Port == 0 {
		return Address{}, false
	}
	return a, true
}

// RemoveAddress forgets a server that stopped, unless another one has taken
// its place.
func RemoveAddress(dir string, pid int) {
	if a, ok := readAddress(dir); ok && a.PID == pid {
		_ = os.Remove(addressPath(dir))
	}
}

func readKnown(dir string) []Instance {
	var list []Instance
	data, err := os.ReadFile(filepath.Join(dir, "instances.json"))
	if err != nil || json.Unmarshal(data, &list) != nil {
		return nil
	}
	return list
}

// Known returns the instances that have connected before, without a server.
func Known(dir string) []Instance { return readKnown(dir) }

func writeKnown(dir string, known map[string]Instance) {
	list := make([]Instance, 0, len(known))
	for _, k := range known {
		list = append(list, k)
	}
	if data, err := json.MarshalIndent(list, "", "  "); err == nil {
		_ = WriteFile(filepath.Join(dir, "instances.json"), data)
	}
}

// ErrRunning means another server already answers for this directory.
var ErrRunning = errors.New("the aos bridge server is already running")

// Lock makes this process the only server for dir. The system releases it when
// the process ends, however it ends. A server that is just stopping still
// holds it, so Lock waits for it; one that answers gives ErrRunning.
func Lock(ctx context.Context, dir string) (release func(), err error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for until := time.Now().Add(startTimeout); ; time.Sleep(25 * time.Millisecond) {
		if err = lockFile(f); err == nil {
			return func() { f.Close() }, nil
		}
		if _, e := Dial(ctx, dir); e == nil {
			err = ErrRunning
			break
		}
		if time.Now().After(until) || ctx.Err() != nil {
			err = fmt.Errorf("another aos bridge server holds %s but does not answer: %w", f.Name(), err)
			break
		}
	}
	f.Close()
	return nil, err
}
