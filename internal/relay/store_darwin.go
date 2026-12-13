//go:build darwin

package relay

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os/exec"
	"strings"
)

const keychainService = "aos.deemwar.relay"
const keychainAccount = "default"

type darwinStore struct {
	fallback *FileStore
	useFile  bool
}

func newPlatformStore(env func(string) string) Store {
	// Respect explicit AOS_CONFIG_DIR (tests, isolated sandboxes) by using FileStore.
	useFile := env != nil && strings.TrimSpace(env("AOS_CONFIG_DIR")) != ""
	return &darwinStore{
		fallback: NewFileStore(env),
		useFile:  useFile,
	}
}

func (s *darwinStore) Load() (*Config, error) {
	if !s.useFile {
		cmd := exec.Command("security", "find-generic-password", "-s", keychainService, "-a", keychainAccount, "-w")
		out, err := cmd.Output()
		if err == nil {
			raw, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
			if decErr == nil {
				var cfg Config
				if json.Unmarshal(raw, &cfg) == nil && cfg.Token != "" && cfg.RelayURL != "" {
					return &cfg, nil
				}
			}
		}
	}
	return s.fallback.Load()
}

func (s *darwinStore) Save(cfg *Config) error {
	if !s.useFile {
		data, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		b64 := base64.StdEncoding.EncodeToString(data)
		// Delete first then add (or -U update) so re-pairing overwrites cleanly.
		cmd := exec.Command("security", "add-generic-password", "-U", "-s", keychainService, "-a", keychainAccount, "-w", b64)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err == nil {
			_ = s.fallback.Clear()
			return nil
		}
	}
	return s.fallback.Save(cfg)
}

func (s *darwinStore) Clear() error {
	if !s.useFile {
		_ = exec.Command("security", "delete-generic-password", "-s", keychainService, "-a", keychainAccount).Run()
	}
	return s.fallback.Clear()
}
