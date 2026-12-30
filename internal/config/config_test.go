package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// setTempHome points HOME/USERPROFILE at a fresh temp dir so tests never
// touch the real user home.
func setTempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestDataDirCreatesDirectory(t *testing.T) {
	home := setTempHome(t)

	dir, err := DataDir()
	if err != nil {
		t.Fatalf("DataDir() error: %v", err)
	}

	want := filepath.Join(home, ".anthesis")
	if dir != want {
		t.Fatalf("DataDir() = %q, want %q", dir, want)
	}

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("DataDir() did not create the directory: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("DataDir() %q is not a directory", dir)
	}
	// POSIX permission bits are only meaningful on Unix; Windows ACLs report
	// wide-open modes regardless of the requested 0o700.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Fatalf("DataDir() %q has group/world permissions: %v", dir, perm)
		}
	}
}

func TestDataDirIsIdempotent(t *testing.T) {
	setTempHome(t)

	first, err := DataDir()
	if err != nil {
		t.Fatalf("first DataDir() error: %v", err)
	}
	second, err := DataDir()
	if err != nil {
		t.Fatalf("second DataDir() error: %v", err)
	}
	if first != second {
		t.Fatalf("DataDir() not stable: %q vs %q", first, second)
	}
}

func TestDefaultConfigPathInsideDataDir(t *testing.T) {
	home := setTempHome(t)

	p, err := DefaultConfigPath()
	if err != nil {
		t.Fatalf("DefaultConfigPath() error: %v", err)
	}

	want := filepath.Join(home, ".anthesis", "anthesis.yaml")
	if p != want {
		t.Fatalf("DefaultConfigPath() = %q, want %q", p, want)
	}
}

func TestDefaultDBPathInsideDataDir(t *testing.T) {
	home := setTempHome(t)

	p, err := DefaultDBPath()
	if err != nil {
		t.Fatalf("DefaultDBPath() error: %v", err)
	}

	want := filepath.Join(home, ".anthesis", "anthesis.db")
	if p != want {
		t.Fatalf("DefaultDBPath() = %q, want %q", p, want)
	}
}

func TestLoadCreatesConfigAtDefaultLocation(t *testing.T) {
	home := setTempHome(t)

	s := NewService()
	if err := s.Load(""); err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	want := filepath.Join(home, ".anthesis", "anthesis.yaml")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("Load() did not create config at %s: %v", want, err)
	}

	// The config must be readable back and viper pointed at it.
	if got := s.ConfigFileUsed(); got != want {
		t.Fatalf("ConfigFileUsed() = %q, want %q", got, want)
	}

	// Secrets must have been generated.
	cfg := s.Get()
	if cfg.SessionSecret == "" {
		t.Fatal("Load() did not generate a session secret")
	}
	if cfg.CredentialSecret == "" {
		t.Fatal("Load() did not generate a credential secret")
	}
}

func TestLoadUsesExplicitConfigPath(t *testing.T) {
	setTempHome(t)

	path := filepath.Join(t.TempDir(), "custom.yaml")
	s := NewService()
	if err := s.Load(path); err != nil {
		t.Fatalf("Load(%q) error: %v", path, err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Load() did not create config at %s: %v", path, err)
	}
	if got := s.ConfigFileUsed(); got != path {
		t.Fatalf("ConfigFileUsed() = %q, want %q", got, path)
	}
}

func TestLoadIgnoresLegacyConfigLocations(t *testing.T) {
	home := setTempHome(t)

	// Legacy config at $HOME/.anthesis.yaml must be ignored; Anthesis only
	// reads ~/.anthesis/anthesis.yaml.
	legacy := filepath.Join(home, ".anthesis.yaml")
	if err := os.WriteFile(legacy, []byte("log_level: debug\n"), 0o600); err != nil {
		t.Fatalf("failed to write legacy config: %v", err)
	}

	s := NewService()
	if err := s.Load(""); err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	want := filepath.Join(home, ".anthesis", "anthesis.yaml")
	if got := s.ConfigFileUsed(); got != want {
		t.Fatalf("ConfigFileUsed() = %q, want %q (legacy file must be ignored)", got, want)
	}

	// The legacy file's value must not have leaked into the loaded config.
	if s.Get().LogLevel == "debug" {
		t.Fatal("Load() read the legacy $HOME/.anthesis.yaml config")
	}

	// The legacy file is left untouched.
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("Load() must not delete the legacy file: %v", err)
	}
}

func TestDefaultConfigSecureCookiesEnabled(t *testing.T) {
	if !DefaultConfig().SecureCookies {
		t.Fatal("DefaultConfig().SecureCookies must default to true")
	}

	setTempHome(t)
	cfgPath := filepath.Join(t.TempDir(), "minimal.yaml")
	content := "web:\n  session_secret: \"0123456789abcdef0123456789abcdef\"\nsecurity:\n  credential_secret: \"0123456789abcdef0123456789abcdef\"\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	s := NewService()
	if err := s.Load(cfgPath); err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if !s.Get().SecureCookies {
		t.Fatal("SecureCookies must stay true when security.secure_cookies is omitted")
	}
}
