package updsign

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSignVerifyAndTamper(t *testing.T) {
	d := t.TempDir()
	pub, err := GenerateKey(filepath.Join(d, "k.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(filepath.Join(d, "k.pem")); st.Mode().Perm() != 0o600 {
		t.Fatal("private key not 0600")
	}
	msg := []byte(`{"sequence":1}`)
	sig, _ := Sign(filepath.Join(d, "k.pem"), msg)
	if err := Verify([]string{pub}, msg, sig); err != nil {
		t.Fatal(err)
	}
	if Verify([]string{pub}, []byte(`{"sequence":2}`), sig) == nil {
		t.Fatal("tampered message verified")
	}
	other, _ := GenerateKey(filepath.Join(d, "o.pem"))
	if Verify([]string{other}, msg, sig) == nil {
		t.Fatal("wrong key verified")
	}
	if Verify([]string{other, pub}, msg, sig) != nil {
		t.Fatal("second pinned key (the backup) must be accepted")
	}
	if Verify([]string{pub}, msg, "!!!") == nil || Verify(nil, msg, sig) == nil {
		t.Fatal("garbage accepted")
	}
}

func TestManifestHashesTheFile(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "logic-2.wasm")
	os.WriteFile(f, []byte("abc"), 0o644)
	a, err := ArtifactFromFile("logic", f+":1.1.0:2")
	if err != nil || a.SHA256 != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || a.Size != 3 || a.File != "logic-2.wasm" {
		t.Fatal(a, err)
	}
	if _, err := ArtifactFromFile("logic", "x"); err == nil {
		t.Fatal("bad spec accepted")
	}
}
