//go:build windows

package relay

import (
	"encoding/json"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winCredTarget          = "aos.deemwar.relay"
	winCredTypeGeneric     = 1
	winCredPersistLocal    = 2
	winCredMaxBlobBytes    = 2560
)

var (
	modAdvapi32     = windows.NewLazySystemDLL("advapi32.dll")
	procCredWriteW  = modAdvapi32.NewProc("CredWriteW")
	procCredReadW   = modAdvapi32.NewProc("CredReadW")
	procCredDeleteW = modAdvapi32.NewProc("CredDeleteW")
	procCredFree    = modAdvapi32.NewProc("CredFree")
)

type winCredential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

type windowsStore struct {
	fallback *FileStore
	useFile  bool
}

func newPlatformStore(env func(string) string) Store {
	useFile := env != nil && strings.TrimSpace(env("AOS_CONFIG_DIR")) != ""
	return &windowsStore{
		fallback: NewFileStore(env),
		useFile:  useFile,
	}
}

func (s *windowsStore) Load() (*Config, error) {
	if !s.useFile {
		if data, ok := winCredRead(winCredTarget); ok {
			var cfg Config
			if json.Unmarshal(data, &cfg) == nil && cfg.Token != "" && cfg.RelayURL != "" {
				return &cfg, nil
			}
		}
	}
	return s.fallback.Load()
}

func (s *windowsStore) Save(cfg *Config) error {
	if !s.useFile {
		data, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		if len(data) <= winCredMaxBlobBytes && winCredWrite(winCredTarget, data) {
			_ = s.fallback.Clear()
			return nil
		}
	}
	return s.fallback.Save(cfg)
}

func (s *windowsStore) Clear() error {
	if !s.useFile {
		winCredDelete(winCredTarget)
	}
	return s.fallback.Clear()
}

func winCredWrite(target string, blob []byte) bool {
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil || len(blob) == 0 {
		return false
	}
	userPtr, _ := windows.UTF16PtrFromString("default")
	cred := winCredential{
		Type:               winCredTypeGeneric,
		TargetName:         targetPtr,
		CredentialBlobSize: uint32(len(blob)),
		CredentialBlob:     &blob[0],
		Persist:            winCredPersistLocal,
		UserName:           userPtr,
	}
	r1, _, _ := procCredWriteW.Call(uintptr(unsafe.Pointer(&cred)), 0)
	return r1 != 0
}

func winCredRead(target string) ([]byte, bool) {
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return nil, false
	}
	var credPtr *winCredential
	r1, _, _ := procCredReadW.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(winCredTypeGeneric),
		0,
		uintptr(unsafe.Pointer(&credPtr)),
	)
	if r1 == 0 || credPtr == nil {
		return nil, false
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(credPtr)))
	if credPtr.CredentialBlob == nil || credPtr.CredentialBlobSize == 0 {
		return nil, false
	}
	src := unsafe.Slice(credPtr.CredentialBlob, credPtr.CredentialBlobSize)
	out := make([]byte, len(src))
	copy(out, src)
	return out, true
}

func winCredDelete(target string) {
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return
	}
	_, _, _ = procCredDeleteW.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(winCredTypeGeneric),
		0,
	)
}
