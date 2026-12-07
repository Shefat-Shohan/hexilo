package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnv(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	content := "# comment\nSWARM_T_A=one\nexport SWARM_T_B=\"two words\"\nSWARM_T_C='three'\nSWARM_T_KEEP=fromfile\n\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SWARM_T_KEEP", "fromenv")
	for _, k := range []string{"SWARM_T_A", "SWARM_T_B", "SWARM_T_C"} {
		os.Unsetenv(k)
		t.Cleanup(func() { os.Unsetenv(k) })
	}

	if err := LoadDotEnv(p); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{"SWARM_T_A": "one", "SWARM_T_B": "two words", "SWARM_T_C": "three", "SWARM_T_KEEP": "fromenv"}
	for k, want := range cases {
		if got := os.Getenv(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestLoadDotEnvMissingFile(t *testing.T) {
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "nope")); err != nil {
		t.Fatalf("missing file should be ignored, got %v", err)
	}
}

func TestAllowedHost(t *testing.T) {
	cases := map[string]string{
		"https://portal.stage.equidesk.io/": "portal.stage.equidesk.io",
		"http://localhost:5173/":            "localhost",
		" Example.COM ":                     "example.com",
		"*.example.com":                     "*.example.com",
		"*":                                 "*",
		"example.com:8443/path?q=1":         "example.com",
		"https://user@site.io/":             "site.io",
		"http://[::1]:8080/":                "::1",
		"":                                  "",
	}
	for in, want := range cases {
		if got := AllowedHost(in); got != want {
			t.Errorf("AllowedHost(%q) = %q, want %q", in, got, want)
		}
	}
}
