package wtree

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	wtreeCACommonName = "wtree local CA"
	caValidity        = 10 * 365 * 24 * time.Hour
	leafValidity      = 365 * 24 * time.Hour
)

// writeFileAtomic writes data to path with the given mode, replacing any
// existing file. The write is staged in a temp file and renamed into place so a
// crash never leaves a half-written file behind.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, path)
}

// writeFileNewAtomic installs a staged file without replacing an existing path,
// including a symlink created after the initial CA checks.
func writeFileNewAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Link(name, path)
}

type caMaterial struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
}

func loadCA(p Paths) (caMaterial, bool, error) {
	var m caMaterial
	tlsDir := filepath.Join(p.Dir, "tls")
	refuse := func(reason string, args ...any) (caMaterial, bool, error) {
		return m, false, fmt.Errorf("refusing to replace or use existing CA material in %s: %s; inspect and repair or restore the CA pair before retrying", tlsDir, fmt.Sprintf(reason, args...))
	}
	if info, err := os.Lstat(tlsDir); err == nil {
		if !info.IsDir() {
			return refuse("TLS directory is not a real directory")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return refuse("cannot inspect TLS directory: %v", err)
	}
	keyPath := filepath.Join(tlsDir, "ca.key")
	certPath := filepath.Join(tlsDir, "ca.pem")
	present := [2]bool{}
	for i, path := range []string{keyPath, certPath} {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return refuse("cannot inspect %s: %v", path, err)
		}
		if !info.Mode().IsRegular() {
			return refuse("%s is not a regular file (symlinks are not supported)", path)
		}
		present[i] = true
	}
	if !present[0] && !present[1] {
		return m, false, nil
	}
	if !present[0] || !present[1] {
		return refuse("both ca.key and ca.pem are required")
	}
	keyData, err := os.ReadFile(keyPath)
	if err != nil {
		return refuse("cannot read %s: %v", keyPath, err)
	}
	certData, err := os.ReadFile(certPath)
	if err != nil {
		return refuse("cannot read %s: %v", certPath, err)
	}
	keyBlock, _ := pem.Decode(keyData)
	if keyBlock == nil || keyBlock.Type != "PRIVATE KEY" {
		return refuse("%s is not a supported PKCS#8 private key", keyPath)
	}
	parsedKey, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return refuse("invalid CA private key in %s: %v", keyPath, err)
	}
	ecdsaKey, ok := parsedKey.(*ecdsa.PrivateKey)
	if !ok {
		return refuse("unsupported CA private key type in %s (ECDSA required)", keyPath)
	}
	certBlock, _ := pem.Decode(certData)
	if certBlock == nil || certBlock.Type != "CERTIFICATE" {
		return refuse("%s is not a PEM certificate", certPath)
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return refuse("invalid CA certificate in %s: %v", certPath, err)
	}
	if !cert.IsCA || !cert.BasicConstraintsValid || (cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0) {
		return refuse("%s is not a usable CA certificate", certPath)
	}
	if now := time.Now(); now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return refuse("CA certificate %s is expired or not yet valid", certPath)
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pub.Equal(&ecdsaKey.PublicKey) {
		return refuse("CA certificate and private key do not match")
	}
	m.key = ecdsaKey
	m.cert = cert
	return m, true, nil
}

func generateCA(now time.Time) (caMaterial, error) {
	var m caMaterial
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return m, fmt.Errorf("generate CA key: %w", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: wtreeCACommonName},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(caValidity),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return m, fmt.Errorf("create CA certificate: %w", err)
	}
	m.key = key
	m.cert, err = x509.ParseCertificate(der)
	if err != nil {
		return m, fmt.Errorf("parse CA certificate: %w", err)
	}
	return m, nil
}

func issueLeaf(ca caMaterial, now time.Time) (*ecdsa.PrivateKey, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate leaf key: %w", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "*.wtree.dev"},
		DNSNames:     []string{"*.wtree.dev", "wtree.dev"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(leafValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return nil, nil, fmt.Errorf("create leaf certificate: %w", err)
	}
	return key, der, nil
}

func trustHint(p Paths) string {
	ca := filepath.Join(p.Dir, "tls", "ca.pem")
	switch runtime.GOOS {
	case "darwin":
		return fmt.Sprintf("trust the local CA once so browsers accept wtree URLs: sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain %s", ca)
	default:
		return fmt.Sprintf("trust the local CA once so browsers accept wtree URLs: sudo cp %s /usr/local/share/ca-certificates/wtree.crt && sudo update-ca-certificates", ca)
	}
}

// ProvisionTLS leaves valid certificates untouched. Invalid explicitly supplied
// or non-default TLS paths are never generated or overwritten; the caller must
// repair them. Otherwise a local CA signs a fresh managed wildcard leaf.
// A newly generated CA prints a trust hint once, guarded by a marker file.
func ProvisionTLS(p Paths, hint io.Writer) (bool, error) {
	if err := validateCertificate(p); err == nil {
		return false, nil
	} else if p.customTLS || filepath.Clean(p.Cert) != filepath.Clean(filepath.Join(p.Dir, "tls", "fullchain.pem")) || filepath.Clean(p.Key) != filepath.Clean(filepath.Join(p.Dir, "tls", "privkey.pem")) {
		return false, fmt.Errorf("custom TLS certificate and key must be supplied and valid; refusing to generate or overwrite them: %w", err)
	}
	now := time.Now()
	ca, reused, err := loadCA(p)
	if err != nil {
		return false, err
	}
	generatedCA := false
	if !reused {
		ca, err = generateCA(now)
		if err != nil {
			return false, err
		}
		generatedCA = true
	}
	leafKey, leafDER, err := issueLeaf(ca, now)
	if err != nil {
		return false, err
	}
	tlsDir := filepath.Join(p.Dir, "tls")
	if generatedCA {
		keyDER, err := x509.MarshalPKCS8PrivateKey(ca.key)
		if err != nil {
			return false, fmt.Errorf("encode CA key: %w", err)
		}
		if err := writeFileNewAtomic(filepath.Join(tlsDir, "ca.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
			return false, fmt.Errorf("write new CA key without overwriting existing material: %w", err)
		}
		if err := writeFileNewAtomic(filepath.Join(tlsDir, "ca.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}), 0644); err != nil {
			return false, fmt.Errorf("write new CA certificate without overwriting existing material (CA pair may be incomplete; inspect it before retrying): %w", err)
		}
	}
	if err := writeFileAtomic(p.Cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}), 0600); err != nil {
		return false, fmt.Errorf("write leaf certificate: %w", err)
	}
	leafKeyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		return false, fmt.Errorf("encode leaf key: %w", err)
	}
	if err := writeFileAtomic(p.Key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: leafKeyDER}), 0600); err != nil {
		return false, fmt.Errorf("write leaf key: %w", err)
	}
	marker := filepath.Join(tlsDir, "ca.trusted-hint-shown")
	if generatedCA {
		if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
			if err := writeFileAtomic(marker, []byte("shown\n"), 0600); err != nil {
				return false, fmt.Errorf("write trust hint marker: %w", err)
			}
			if hint != nil {
				fmt.Fprintln(hint, trustHint(p))
			}
		}
	}
	return generatedCA, nil
}
