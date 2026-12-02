package wtree

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolvePaths(t *testing.T) {
	tests := []struct {
		name, goos, home, xdg, override, cert, key, fallback string
		wantDir, wantCert, wantKey, wantErr                  string
		customTLS                                            bool
	}{
		{name: "linux home", goos: "linux", home: "/home/alice", wantDir: "/home/alice/.config/wtree"},
		{name: "darwin home with spaces", goos: "darwin", home: "/Users/Alice Smith", wantDir: "/Users/Alice Smith/.config/wtree"},
		{name: "linux xdg with spaces", goos: "linux", home: "/home/alice", xdg: "/config space", wantDir: "/config space/wtree"},
		{name: "darwin xdg without home", goos: "darwin", xdg: "/config space", wantDir: "/config space/wtree"},
		{name: "linux xdg without home", goos: "linux", xdg: "/configs", wantDir: "/configs/wtree"},
		{name: "linux relative xdg", goos: "linux", home: "/home/alice", xdg: "relative", wantErr: "$XDG_CONFIG_HOME is relative"},
		{name: "darwin relative xdg", goos: "darwin", home: "/Users/alice", xdg: "relative", wantErr: "$XDG_CONFIG_HOME is relative"},
		{name: "linux missing home", goos: "linux", wantErr: "$HOME"},
		{name: "darwin missing home", goos: "darwin", wantErr: "$HOME"},
		{name: "linux relative home", goos: "linux", home: "relative", wantErr: "$HOME is relative"},
		{name: "darwin relative home", goos: "darwin", home: "relative", wantErr: "$HOME is relative"},
		{name: "override bypasses relative xdg and missing home", goos: "darwin", xdg: "relative", override: "relative config", wantDir: "relative config"},
		{name: "explicit override takes precedence", goos: "linux", home: "/home/alice", xdg: "/xdg", override: "/custom dir", wantDir: "/custom dir"},
		{name: "certificate only", goos: "linux", home: "/home/alice", cert: "/custom/cert.pem", wantDir: "/home/alice/.config/wtree", wantCert: "/custom/cert.pem", customTLS: true},
		{name: "key only", goos: "darwin", home: "/Users/alice", key: "/custom/key.pem", wantDir: "/Users/alice/.config/wtree", wantKey: "/custom/key.pem", customTLS: true},
		{name: "both tls overrides", goos: "linux", home: "/home/alice", cert: "/custom/cert.pem", key: "/custom/key.pem", wantDir: "/home/alice/.config/wtree", wantCert: "/custom/cert.pem", wantKey: "/custom/key.pem", customTLS: true},
		{name: "custom tls matching default still marked custom", goos: "linux", home: "/home/alice", cert: "/home/alice/.config/wtree/tls/fullchain.pem", wantDir: "/home/alice/.config/wtree", wantCert: "/home/alice/.config/wtree/tls/fullchain.pem", customTLS: true},
		{name: "other platform root", goos: "other", xdg: "relative", fallback: "/platform config", wantDir: "/platform config/wtree"},
		{name: "other platform override", goos: "other", override: "/custom", wantDir: "/custom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := resolvePaths(tt.goos, tt.home, tt.xdg, tt.override, tt.cert, tt.key, tt.fallback)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got error %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cert, key := tt.wantCert, tt.wantKey
			if cert == "" {
				cert = filepath.Join(tt.wantDir, "tls", "fullchain.pem")
			}
			if key == "" {
				key = filepath.Join(tt.wantDir, "tls", "privkey.pem")
			}
			want := Paths{Dir: tt.wantDir, Cert: cert, Key: key, Registry: filepath.Join(tt.wantDir, "routes.json"), Config: filepath.Join(tt.wantDir, "Caddyfile"), customTLS: tt.customTLS}
			if p != want {
				t.Fatalf("got %+v, want %+v", p, want)
			}
		})
	}
}

func TestLegacyDarwinConfigDir(t *testing.T) {
	for _, tt := range []struct {
		home, want string
		wantErr    bool
	}{
		{home: "/Users/Alice Smith", want: "/Users/Alice Smith/Library/Application Support/wtree"},
		{home: "relative", wantErr: true},
		{wantErr: true},
	} {
		got, err := legacyDarwinConfigDir(tt.home)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("legacyDarwinConfigDir(%q) = %q, %v; want %q, error=%v", tt.home, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestConfigPathsEnvironment(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("XDG behavior applies to Linux and macOS")
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "/config with spaces")
	t.Setenv("WTREE_CONFIG_DIR", "")
	t.Setenv("WTREE_CERT_FILE", "/custom cert")
	t.Setenv("WTREE_KEY_FILE", "")
	p, err := ConfigPaths()
	if err != nil || p.Dir != "/config with spaces/wtree" || p.Cert != "/custom cert" || !p.customTLS {
		t.Fatalf("ConfigPaths() = %+v, %v", p, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "relative")
	if _, err := ConfigPaths(); err == nil {
		t.Fatal("expected error for relative XDG_CONFIG_HOME")
	}
	t.Setenv("WTREE_CONFIG_DIR", "explicit")
	if p, err := ConfigPaths(); err != nil || p.Dir != "explicit" {
		t.Fatalf("explicit override: ConfigPaths() = %+v, %v", p, err)
	}
}
