package wtree

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func testPaths(t *testing.T) Paths {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "tls"), 0700); err != nil {
		t.Fatal(err)
	}
	return Paths{
		Dir:      dir,
		Cert:     filepath.Join(dir, "tls", "fullchain.pem"),
		Key:      filepath.Join(dir, "tls", "privkey.pem"),
		Registry: filepath.Join(dir, "routes.json"),
		Config:   filepath.Join(dir, "Caddyfile"),
	}
}

func caPath(p Paths) string { return filepath.Join(p.Dir, "tls", "ca.pem") }

func parseFirstCert(t *testing.T, path string) *x509.Certificate {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		t.Fatalf("no PEM in %s", path)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func TestProvisionGeneratesWildcard(t *testing.T) {
	p := testPaths(t)
	var hint bytes.Buffer
	generated, err := ProvisionTLS(p, &hint)
	if err != nil || !generated {
		t.Fatalf("generated=%v err=%v", generated, err)
	}
	if err := validateCertificate(p); err != nil {
		t.Fatalf("generated cert fails validation: %v", err)
	}
	leaf := parseFirstCert(t, p.Cert)
	ca := parseFirstCert(t, caPath(p))
	leafLife := leaf.NotAfter.Sub(leaf.NotBefore)
	if leafLife < 300*24*time.Hour || leafLife > 400*24*time.Hour {
		t.Fatalf("leaf validity %v not ~1 year", leafLife)
	}
	caLife := ca.NotAfter.Sub(ca.NotBefore)
	if caLife < 3500*24*time.Hour || caLife > 3700*24*time.Hour {
		t.Fatalf("CA validity %v not ~10 years", caLife)
	}
	lines := strings.Split(strings.TrimSpace(hint.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("hint should be exactly one line, got %d: %q", len(lines), hint.String())
	}
	if !strings.Contains(lines[0], caPath(p)) {
		t.Fatalf("hint does not mention CA path: %q", lines[0])
	}
}

func TestProvisionIdempotent(t *testing.T) {
	p := testPaths(t)
	var h1, h2 bytes.Buffer
	if _, err := ProvisionTLS(p, &h1); err != nil {
		t.Fatal(err)
	}
	caBefore, err := os.ReadFile(caPath(p))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ProvisionTLS(p, &h2); err != nil {
		t.Fatal(err)
	}
	if h2.Len() != 0 {
		t.Fatalf("second call printed hint: %q", h2.String())
	}
	caAfter, err := os.ReadFile(caPath(p))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(caBefore, caAfter) {
		t.Fatal("CA changed on idempotent re-provision")
	}
}

func TestProvisionReusesCAForExpiredLeaf(t *testing.T) {
	p := testPaths(t)
	var h1 bytes.Buffer
	if _, err := ProvisionTLS(p, &h1); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p.Cert); err != nil {
		t.Fatal(err)
	}
	caBefore, err := os.ReadFile(caPath(p))
	if err != nil {
		t.Fatal(err)
	}
	var h2 bytes.Buffer
	generated, err := ProvisionTLS(p, &h2)
	if err != nil {
		t.Fatal(err)
	}
	if generated {
		t.Fatal("regenerated CA when only the leaf was missing")
	}
	caAfter, err := os.ReadFile(caPath(p))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(caBefore, caAfter) {
		t.Fatal("CA changed on leaf regeneration")
	}
	if h2.Len() != 0 {
		t.Fatalf("hint re-shown: %q", h2.String())
	}
}

func TestProvisionCustomPathsNeverWriteInvalidPair(t *testing.T) {
	for _, tc := range []struct {
		name, override, contents string
	}{
		{"both malformed", "both", "malformed"},
		{"certificate only malformed", "cert", "malformed"},
		{"key only malformed", "key", "malformed"},
		{"explicit default paths malformed", "default", "malformed"},
		{"missing pair", "both", "missing"},
		{"missing key", "both", "missing-key"},
		{"expired", "both", "expired"},
		{"wrong SAN", "both", "wrong-san"},
		{"mismatched key", "both", "mismatch"},
		{"direct custom paths", "direct", "malformed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("WTREE_CONFIG_DIR", dir)
			t.Setenv("WTREE_CERT_FILE", "")
			t.Setenv("WTREE_KEY_FILE", "")
			customCert := filepath.Join(dir, "custom", "cert.pem")
			customKey := filepath.Join(dir, "custom", "key.pem")
			switch tc.override {
			case "both":
				t.Setenv("WTREE_CERT_FILE", customCert)
				t.Setenv("WTREE_KEY_FILE", customKey)
			case "cert":
				t.Setenv("WTREE_CERT_FILE", customCert)
			case "key":
				t.Setenv("WTREE_KEY_FILE", customKey)
			case "default":
				t.Setenv("WTREE_CERT_FILE", filepath.Join(dir, "tls", "fullchain.pem"))
				t.Setenv("WTREE_KEY_FILE", filepath.Join(dir, "tls", "privkey.pem"))
			}
			p, err := ConfigPaths()
			if err != nil {
				t.Fatal(err)
			}
			if tc.override == "direct" {
				p.Cert, p.Key = customCert, customKey
			}
			for _, path := range []string{p.Cert, p.Key} {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.contents {
			case "malformed":
				for _, path := range []string{p.Cert, p.Key} {
					if err := os.WriteFile(path, []byte("user material: "+path), 0600); err != nil {
						t.Fatal(err)
					}
				}
			case "missing-key":
				if err := os.WriteFile(p.Cert, []byte("user certificate"), 0600); err != nil {
					t.Fatal(err)
				}
			case "expired", "wrong-san", "mismatch":
				now := time.Now()
				before, after := now.Add(-time.Hour), now.Add(time.Hour)
				names := []string{"*.wtree.dev"}
				if tc.contents == "expired" {
					before, after = now.Add(-2*time.Hour), now.Add(-time.Hour)
				}
				if tc.contents == "wrong-san" {
					names = []string{"example.com"}
				}
				testCertificate(t, p, names, before, after, tc.contents == "mismatch")
			}
			before := make(map[string][]byte)
			for _, path := range []string{p.Cert, p.Key} {
				data, err := os.ReadFile(path)
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				before[path] = data
			}
			var hint bytes.Buffer
			generated, err := ProvisionTLS(p, &hint)
			if err == nil || generated {
				t.Errorf("invalid custom pair: generated=%v err=%v; want error without generation", generated, err)
			}
			for path, original := range before {
				data, err := os.ReadFile(path)
				if original == nil {
					if !os.IsNotExist(err) {
						t.Errorf("missing user file %s was created: %v", path, err)
					}
				} else if err != nil || !bytes.Equal(data, original) {
					t.Errorf("user file %s changed: %v", path, err)
				}
			}
			if _, err := os.Stat(caPath(p)); !os.IsNotExist(err) {
				t.Errorf("CA created for invalid custom pair: %v", err)
			}
			if hint.Len() != 0 {
				t.Errorf("unexpected trust hint: %q", hint.String())
			}
		})
	}
}

func TestProvisionRotatesExpiredManagedLeaf(t *testing.T) {
	p := testPaths(t)
	if _, err := ProvisionTLS(p, io.Discard); err != nil {
		t.Fatal(err)
	}
	caBefore, err := os.ReadFile(caPath(p))
	if err != nil {
		t.Fatal(err)
	}
	caKeyPath := filepath.Join(p.Dir, "tls", "ca.key")
	caKeyBefore, err := os.ReadFile(caKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	testCertificate(t, p, []string{"*.wtree.dev"}, now.Add(-2*time.Hour), now.Add(-time.Hour), false)
	generated, err := ProvisionTLS(p, io.Discard)
	if err != nil || generated {
		t.Fatalf("rotate managed leaf: generated=%v err=%v", generated, err)
	}
	if err := validateCertificate(p); err != nil {
		t.Fatalf("rotated leaf: %v", err)
	}
	caAfter, err := os.ReadFile(caPath(p))
	if err != nil || !bytes.Equal(caBefore, caAfter) {
		t.Fatalf("CA changed during managed leaf rotation: %v", err)
	}
	caKeyAfter, err := os.ReadFile(caKeyPath)
	if err != nil || !bytes.Equal(caKeyBefore, caKeyAfter) {
		t.Fatalf("CA key changed during managed leaf rotation: %v", err)
	}
	if err := parseFirstCert(t, p.Cert).CheckSignatureFrom(parseFirstCert(t, caPath(p))); err != nil {
		t.Fatalf("rotated leaf not signed by preserved CA: %v", err)
	}
}

func TestProvisionRespectsValidCustomPair(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WTREE_CONFIG_DIR", dir)
	t.Setenv("WTREE_CERT_FILE", filepath.Join(dir, "cert.pem"))
	t.Setenv("WTREE_KEY_FILE", filepath.Join(dir, "key.pem"))
	p, err := ConfigPaths()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	testCertificate(t, p, []string{"*.wtree.dev"}, now.Add(-time.Hour), now.Add(time.Hour), false)
	certBefore, err := os.ReadFile(p.Cert)
	if err != nil {
		t.Fatal(err)
	}
	keyBefore, err := os.ReadFile(p.Key)
	if err != nil {
		t.Fatal(err)
	}
	var hint bytes.Buffer
	generated, err := ProvisionTLS(p, &hint)
	if err != nil || generated || hint.Len() != 0 {
		t.Fatalf("valid custom pair: generated=%v err=%v hint=%q", generated, err, hint.String())
	}
	for path, before := range map[string][]byte{p.Cert: certBefore, p.Key: keyBefore} {
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Errorf("valid custom file %s changed: %v", path, err)
		}
	}
	if _, err := os.Stat(caPath(p)); !os.IsNotExist(err) {
		t.Errorf("CA created for valid custom pair: %v", err)
	}
}

// snapshotTLS records fixture contents, including symlinks, to detect any writes.
func snapshotTLS(t *testing.T, dir string) map[string]string {
	t.Helper()
	result := make(map[string]string)
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		value := info.Mode().String()
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			value += string(data)
		} else if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			value += target
		}
		result[rel] = value
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestProvisionRejectsUnusableCAWithoutWrites(t *testing.T) {
	for _, kind := range []string{"key only", "cert only", "malformed key", "malformed cert", "unsupported key", "rsa", "mismatch", "non-CA cert", "dangling symlink", "existing symlink", "directory"} {
		t.Run(kind, func(t *testing.T) {
			p := testPaths(t)
			ca, err := generateCA(time.Now())
			if err != nil {
				t.Fatal(err)
			}
			keyDER, err := x509.MarshalPKCS8PrivateKey(ca.key)
			if err != nil {
				t.Fatal(err)
			}
			key := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
			cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})
			switch kind {
			case "key only":
				cert = nil
			case "cert only":
				key = nil
			case "malformed key":
				key = []byte("not a key")
			case "malformed cert":
				cert = []byte("not a certificate")
			case "unsupported key":
				der, err := x509.MarshalECPrivateKey(ca.key)
				if err != nil {
					t.Fatal(err)
				}
				key = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
			case "rsa":
				rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
				if err != nil {
					t.Fatal(err)
				}
				der, err := x509.MarshalPKCS8PrivateKey(rsaKey)
				if err != nil {
					t.Fatal(err)
				}
				key = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
				tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "fixture RSA CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
				der, err = x509.CreateCertificate(rand.Reader, tmpl, tmpl, &rsaKey.PublicKey, rsaKey)
				if err != nil {
					t.Fatal(err)
				}
				cert = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
			case "mismatch":
				other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
				if err != nil {
					t.Fatal(err)
				}
				der, err := x509.MarshalPKCS8PrivateKey(other)
				if err != nil {
					t.Fatal(err)
				}
				key = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
			case "non-CA cert":
				tmpl := &x509.Certificate{SerialNumber: big.NewInt(3), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
				der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &ca.key.PublicKey, ca.key)
				if err != nil {
					t.Fatal(err)
				}
				cert = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
			}
			keyPath := filepath.Join(p.Dir, "tls", "ca.key")
			if key != nil {
				if err := os.WriteFile(keyPath, key, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if cert != nil {
				if err := os.WriteFile(caPath(p), cert, 0644); err != nil {
					t.Fatal(err)
				}
			}
			if strings.Contains(kind, "symlink") || kind == "directory" {
				if err := os.Remove(keyPath); err != nil {
					t.Fatal(err)
				}
				switch kind {
				case "directory":
					err = os.Mkdir(keyPath, 0700)
				case "existing symlink":
					err = os.Symlink("ca.pem", keyPath)
				default:
					err = os.Symlink("missing", keyPath)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(p.Cert, []byte("invalid leaf"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p.Key, []byte("invalid leaf key"), 0600); err != nil {
				t.Fatal(err)
			}
			before := snapshotTLS(t, p.Dir)
			var hint bytes.Buffer
			generated, err := ProvisionTLS(p, &hint)
			if err == nil || generated {
				t.Errorf("generated=%v err=%v; want an actionable error", generated, err)
			}
			if err != nil && (!strings.Contains(err.Error(), "CA") || !strings.Contains(err.Error(), "refus")) {
				t.Errorf("error not actionable: %v", err)
			}
			if hint.Len() != 0 {
				t.Errorf("unexpected hint: %q", hint.String())
			}
			after := snapshotTLS(t, p.Dir)
			if !reflect.DeepEqual(before, after) {
				t.Error("TLS fixture changed on CA rejection")
			}
		})
	}
}

func TestWriteFileNewAtomicNeverReplacesPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ca.key")
	if err := writeFileNewAtomic(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeFileNewAtomic(path, []byte("replacement"), 0600); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing file: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "original" {
		t.Fatalf("file changed: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	if err := writeFileNewAtomic(path, []byte("replacement"), 0600); !errors.Is(err, os.ErrExist) {
		t.Fatalf("dangling symlink: %v", err)
	}
	if target, err := os.Readlink(path); err != nil || target != "missing" {
		t.Fatalf("symlink changed: %v", err)
	}
}

func TestProvisionRejectsInaccessibleCAPaths(t *testing.T) {
	t.Run("non-directory parent", func(t *testing.T) {
		dir := t.TempDir()
		parent := filepath.Join(dir, "not-a-directory")
		if err := os.WriteFile(parent, []byte("preserve"), 0600); err != nil {
			t.Fatal(err)
		}
		p := Paths{Dir: parent, Cert: filepath.Join(parent, "tls", "fullchain.pem"), Key: filepath.Join(parent, "tls", "privkey.pem")}
		before := snapshotTLS(t, dir)
		generated, err := ProvisionTLS(p, nil)
		if generated || err == nil || !strings.Contains(err.Error(), "cannot inspect") {
			t.Fatalf("generated=%v err=%v", generated, err)
		}
		if !reflect.DeepEqual(before, snapshotTLS(t, dir)) {
			t.Error("fixture changed")
		}
	})
	t.Run("symlinked TLS directory", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "target")
		if err := os.Mkdir(target, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "tls")); err != nil {
			t.Fatal(err)
		}
		p := Paths{Dir: dir, Cert: filepath.Join(dir, "tls", "fullchain.pem"), Key: filepath.Join(dir, "tls", "privkey.pem")}
		before := snapshotTLS(t, dir)
		generated, err := ProvisionTLS(p, nil)
		if generated || err == nil || !strings.Contains(err.Error(), "refus") {
			t.Fatalf("generated=%v err=%v", generated, err)
		}
		if !reflect.DeepEqual(before, snapshotTLS(t, dir)) {
			t.Error("fixture changed")
		}
	})
	for _, name := range []string{"ca.key", "ca.pem"} {
		t.Run("unreadable "+name, func(t *testing.T) {
			p := testPaths(t)
			if _, err := ProvisionTLS(p, nil); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(p.Cert); err != nil {
				t.Fatal(err)
			}
			before := snapshotTLS(t, p.Dir)
			path := filepath.Join(p.Dir, "tls", name)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0000); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(path, info.Mode().Perm())
			if _, err := os.ReadFile(path); err == nil {
				t.Skip("current user can read permissionless files")
			}
			generated, err := ProvisionTLS(p, nil)
			if generated || err == nil || !strings.Contains(err.Error(), "cannot read") {
				t.Fatalf("generated=%v err=%v", generated, err)
			}
			if err := os.Chmod(path, info.Mode().Perm()); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, snapshotTLS(t, p.Dir)) {
				t.Error("fixture changed")
			}
		})
	}
}

func TestProvisionRespectsExistingValidCert(t *testing.T) {
	p := testPaths(t)
	testCertificate(t, p, []string{"*.wtree.dev"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), false)
	var hint bytes.Buffer
	generated, err := ProvisionTLS(p, &hint)
	if generated || err != nil {
		t.Fatalf("must not touch user-provisioned certs: generated=%v err=%v", generated, err)
	}
	if _, err := os.Stat(caPath(p)); !os.IsNotExist(err) {
		t.Fatalf("created a CA for a user-provisioned cert: %v", err)
	}
}
