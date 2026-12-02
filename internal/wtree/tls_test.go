package wtree

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"io"
	"os"
	"path/filepath"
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
