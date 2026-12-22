// Package updsign makes and checks the signed update manifest: one JSON file plus a detached ECDSA P-256 signature
// over its exact bytes. The phone pins the public keys; it never trusts the server, only the signature and the hashes.
package updsign

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Artifact struct {
	Kind       string `json:"kind"` // "ui" or "logic"
	Version    string `json:"version"`
	Code       int    `json:"code"` // monotonic per kind: the phone only moves forward
	File       string `json:"file"` // relative to the channel URL, no slashes
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	MinHostAPI int    `json:"min_host_api"`
}

type Manifest struct {
	Schema     int        `json:"schema"`
	Channel    string     `json:"channel"`
	Sequence   int64      `json:"sequence"`
	Created    string     `json:"created"`
	MinHostAPI int        `json:"min_host_api"`
	Notes      string     `json:"notes"`
	Artifacts  []Artifact `json:"artifacts"`
}

// GenerateKey writes a PKCS8 PEM private key (0600) and returns the public key as base64 SPKI DER (what the app pins).
func GenerateKey(privPath string) (string, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(privPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return "", err
	}
	pub, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(pub), nil
}

func loadPriv(path string) (*ecdsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, errors.New("no PEM block")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok || ek.Curve != elliptic.P256() {
		return nil, errors.New("not a P-256 key")
	}
	return ek, nil
}

// Sign returns base64 DER ECDSA over SHA-256 of msg.
func Sign(privPath string, msg []byte) (string, error) {
	k, err := loadPriv(privPath)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, k, h[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// Verify checks sig against any of the pinned base64 SPKI keys.
func Verify(pinned []string, msg []byte, sigB64 string) error {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil {
		return errors.New("bad signature encoding")
	}
	h := sha256.Sum256(msg)
	for _, p := range pinned {
		der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(p))
		if err != nil {
			continue
		}
		pk, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			continue
		}
		if ek, ok := pk.(*ecdsa.PublicKey); ok && ecdsa.VerifyASN1(ek, h[:], sig) {
			return nil
		}
	}
	return errors.New("signature does not match any pinned key")
}

// Spec is one artifact to put in a manifest: path:version:code.
func ArtifactFromFile(kind, spec string) (Artifact, error) {
	p := strings.Split(spec, ":")
	if len(p) != 3 {
		return Artifact{}, fmt.Errorf("artifact %q must be path:version:code", spec)
	}
	code, err := strconv.Atoi(p[2])
	if err != nil || code < 1 {
		return Artifact{}, fmt.Errorf("bad code in %q", spec)
	}
	b, err := os.ReadFile(p[0])
	if err != nil {
		return Artifact{}, err
	}
	sum := sha256.Sum256(b)
	return Artifact{Kind: kind, Version: p[1], Code: code, File: filepath.Base(p[0]), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b)), MinHostAPI: 1}, nil
}

func NewManifest(channel string, seq int64, minHost int, notes string, arts []Artifact) ([]byte, error) {
	m := Manifest{Schema: 1, Channel: channel, Sequence: seq, Created: time.Now().UTC().Format(time.RFC3339), MinHostAPI: minHost, Notes: notes, Artifacts: arts}
	return json.MarshalIndent(m, "", "  ")
}
