package wtree

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

type Paths struct {
	Dir, Cert, Key, Registry, Config string
	customTLS                        bool
}

func ConfigPaths() (Paths, error) {
	override := os.Getenv("WTREE_CONFIG_DIR")
	var otherConfigRoot string
	if override == "" && runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		var err error
		otherConfigRoot, err = os.UserConfigDir()
		if err != nil {
			return Paths{}, err
		}
	}
	return resolvePaths(runtime.GOOS, os.Getenv("HOME"), os.Getenv("XDG_CONFIG_HOME"), override,
		os.Getenv("WTREE_CERT_FILE"), os.Getenv("WTREE_KEY_FILE"), otherConfigRoot)
}

// resolvePaths has no filesystem or environment side effects. otherConfigRoot is
// the os.UserConfigDir result for platforms other than Linux and macOS.
func resolvePaths(goos, home, xdg, override, cert, key, otherConfigRoot string) (Paths, error) {
	dir := override
	if dir == "" {
		var root string
		switch goos {
		case "linux", "darwin":
			if xdg != "" {
				if !filepath.IsAbs(xdg) {
					return Paths{}, errors.New("path in $XDG_CONFIG_HOME is relative")
				}
				root = xdg
			} else {
				if home == "" {
					return Paths{}, errors.New("neither $XDG_CONFIG_HOME nor $HOME are defined")
				}
				if !filepath.IsAbs(home) {
					return Paths{}, errors.New("path in $HOME is relative")
				}
				root = filepath.Join(home, ".config")
			}
		default:
			if otherConfigRoot == "" {
				return Paths{}, errors.New("user configuration directory is not defined")
			}
			root = otherConfigRoot
		}
		dir = filepath.Join(root, "wtree")
	}
	customTLS := cert != "" || key != ""
	if cert == "" {
		cert = filepath.Join(dir, "tls", "fullchain.pem")
	}
	if key == "" {
		key = filepath.Join(dir, "tls", "privkey.pem")
	}
	return Paths{Dir: dir, Cert: cert, Key: key, Registry: filepath.Join(dir, "routes.json"), Config: filepath.Join(dir, "Caddyfile"), customTLS: customTLS}, nil
}

// legacyDarwinConfigDir resolves the pre-XDG macOS default without consulting XDG.
func legacyDarwinConfigDir(home string) (string, error) {
	if home == "" {
		return "", errors.New("$HOME is not defined")
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("path in $HOME is relative")
	}
	return filepath.Join(home, "Library", "Application Support", "wtree"), nil
}
