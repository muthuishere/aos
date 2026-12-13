package relay

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/muthuishere/aos/internal/cli"
)

// ErrNotPaired is returned when no relay credentials are stored.
var ErrNotPaired = errors.New("not paired with Deemwar MCP Store")

// Config holds revocable device-scoped relay credentials issued by the Store.
type Config struct {
	API          string `json:"api"`
	Token        string `json:"token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    string `json:"expires_at"`
	Tenant       string `json:"tenant"`
	Name         string `json:"name"`
	URL          string `json:"url"`
	RelayURL     string `json:"relay"`
	RefreshURL   string `json:"refresh"`
	Device       string `json:"device,omitempty"`
}

// Store persists revocable relay credentials.
type Store interface {
	Load() (*Config, error)
	Save(*Config) error
	Clear() error
}

// FileStore stores credentials as a 0600 JSON file inside a 0700 directory.
type FileStore struct {
	Path string
	mu   sync.Mutex
}

// NewFileStore returns a FileStore at <ConfigDir>/deemwar-relay.json.
func NewFileStore(env func(string) string) *FileStore {
	return &FileStore{Path: filepath.Join(cli.ConfigDir(env), "deemwar-relay.json")}
}

func (f *FileStore) Load() (*Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := os.ReadFile(f.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotPaired
		}
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if cfg.Token == "" || cfg.RelayURL == "" {
		return nil, ErrNotPaired
	}
	return &cfg, nil
}

func (f *FileStore) Save(cfg *Config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := f.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.Path)
}

func (f *FileStore) Clear() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	err := os.Remove(f.Path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// DefaultStore returns the platform credential store (macOS Keychain, Windows
// Credential Manager via Win32, or 0600 file on Linux/headless fallback).
func DefaultStore(env func(string) string) Store {
	return newPlatformStore(env)
}
