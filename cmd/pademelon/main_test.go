package main

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestResolveSnapshotAutoRefresh checks the flag and the environment
// variable of the snapshot refresh for open panels. The flag is the
// default, and the environment variable overrides it. A bad value is an
// error, not a silent "off". main has the minimum rule, next to the flag.
func TestResolveSnapshotAutoRefresh(t *testing.T) {
	tests := []struct {
		name    string
		flag    time.Duration
		env     string
		want    time.Duration
		wantErr bool
	}{
		{name: "flag passes through", flag: 60 * time.Second, want: 60 * time.Second},
		{name: "disabled by default", want: 0},
		{name: "env overrides the flag", flag: 60 * time.Second, env: "120s", want: 120 * time.Second},
		{name: "env disables", flag: 60 * time.Second, env: "0s", want: 0},
		{name: "garbage env is an error", env: "soon", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PADAMELON_SNAPSHOT_AUTO_REFRESH", tc.env)
			got, err := resolveSnapshotAutoRefresh(tc.flag)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Errorf("resolveSnapshotAutoRefresh = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestResolveTokenPrecedence checks the order: flag, then
// $PADAMELON_TOKEN, then the file named by $PADAMELON_TOKEN_FILE.
func TestResolveTokenPrecedence(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("from-file-0123456789\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		flagValue string
		env       string
		file      string
		want      string
	}{
		{name: "flag wins", flagValue: "from-flag-0123456789", env: "from-env-0123456789", file: tokenFile, want: "from-flag-0123456789"},
		{name: "env over file", env: "from-env-0123456789", file: tokenFile, want: "from-env-0123456789"},
		{name: "file last", file: tokenFile, want: "from-file-0123456789"},
		{name: "nothing set", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PADAMELON_TOKEN", tc.env)
			t.Setenv("PADAMELON_TOKEN_FILE", tc.file)
			got, source, err := resolveToken(tc.flagValue)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("token = %q, want %q", got, tc.want)
			}
			switch {
			case tc.flagValue != "":
				if source != "flag" {
					t.Errorf("source = %q, want flag", source)
				}
			case tc.env != "":
				if source != "environment" {
					t.Errorf("source = %q, want environment", source)
				}
			case tc.file != "":
				if source != "file "+tokenFile {
					t.Errorf("source = %q, want file path", source)
				}
			}
		})
	}
}

// TestResolveTokenFileTrimsWhitespace covers the Docker-secrets case: the
// file conventionally ends with a newline, which must not become part of
// the token.
func TestResolveTokenFileTrimsWhitespace(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("  secret-token-0123456789  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PADAMELON_TOKEN", "")
	t.Setenv("PADAMELON_TOKEN_FILE", tokenFile)
	got, _, err := resolveToken("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "secret-token-0123456789" {
		t.Errorf("token = %q, want %q (trimmed)", got, "secret-token-0123456789")
	}
}

// TestResolveTokenRefusesWeakTokens: a short token, or the example value
// from the compose files, is refused at startup.
func TestResolveTokenRefusesWeakTokens(t *testing.T) {
	t.Setenv("PADAMELON_TOKEN_FILE", "")
	for _, weak := range []string{"short", "0123456789abcde", placeholderToken} {
		t.Setenv("PADAMELON_TOKEN", weak)
		if _, _, err := resolveToken(""); err == nil {
			t.Errorf("token %q was accepted", weak)
		}
	}
	t.Setenv("PADAMELON_TOKEN", "0123456789abcdef")
	if _, _, err := resolveToken(""); err != nil {
		t.Errorf("a 16-character token was refused: %v", err)
	}
}

// TestResolveTokenRejectsEmpty checks that a value that you set but that is
// empty is an error. It must not silently turn auth off.
func TestResolveTokenRejectsEmpty(t *testing.T) {
	cases := []struct {
		name      string
		flagValue string
		env       string
		file      string
	}{
		{name: "whitespace flag", flagValue: "   "},
		{name: "whitespace env", env: "  "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PADAMELON_TOKEN", tc.env)
			t.Setenv("PADAMELON_TOKEN_FILE", tc.file)
			_, _, err := resolveToken(tc.flagValue)
			if err == nil {
				t.Error("empty configured token should be an error")
			}
		})
	}

	t.Run("missing file", func(t *testing.T) {
		t.Setenv("PADAMELON_TOKEN", "")
		t.Setenv("PADAMELON_TOKEN_FILE", filepath.Join(t.TempDir(), "nope"))
		if _, _, err := resolveToken(""); err == nil {
			t.Error("unreadable token file should be an error")
		}
	})
}

// TestResolveAllowActions checks the flag and the environment variable of
// the action switch. The flag is the default, and the environment variable
// overrides it. A bad value is an error, not a silent false.
func TestResolveAllowActions(t *testing.T) {
	tests := []struct {
		name    string
		flag    bool
		env     string
		want    bool
		wantErr bool
	}{
		{name: "flag off, nothing set", want: false},
		{name: "flag on, nothing set", flag: true, want: true},
		{name: "env overrides a false flag", env: "1", want: true},
		{name: "env false beats a true flag", flag: true, env: "false", want: false},
		{name: "garbage env is an error", env: "yes-please", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PADAMELON_ALLOW_ACTIONS", tc.env)
			got, err := resolveAllowActions(tc.flag)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Errorf("resolveAllowActions = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestResolveTruenasKeyPrecedence checks the order of the middleware key: flag,
// then $TRUENAS_API_KEY, then the file named by $TRUENAS_API_KEY_FILE.
func TestResolveTruenasKeyPrecedence(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		flagValue string
		env       string
		file      string
		want      string
	}{
		{name: "flag wins", flagValue: "from-flag", env: "from-env", file: keyFile, want: "from-flag"},
		{name: "env over file", env: "from-env", file: keyFile, want: "from-env"},
		{name: "file last", file: keyFile, want: "from-file"},
		{name: "nothing set", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TRUENAS_API_KEY", tc.env)
			t.Setenv("TRUENAS_API_KEY_FILE", tc.file)
			got, _, err := resolveTruenasKey(tc.flagValue)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("key = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestResolveTruenasKeyRejectsEmpty covers the configured-but-empty case:
// a typo must be an error, never a silent integration-off.
func TestResolveTruenasKeyRejectsEmpty(t *testing.T) {
	t.Setenv("TRUENAS_API_KEY", "   ")
	if _, _, err := resolveTruenasKey(""); err == nil {
		t.Fatal("whitespace-only key resolved cleanly; it must be an error")
	}
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRUENAS_API_KEY", "")
	t.Setenv("TRUENAS_API_KEY_FILE", keyFile)
	if _, _, err := resolveTruenasKey(""); err == nil {
		t.Fatal("empty key file resolved cleanly; it must be an error")
	}
}

// TestResolveTruenasHostAndUser covers the smaller settings: host falls
// back to $TRUENAS_HOST, user to $TRUENAS_USER, user defaults to pademelon.
func TestResolveTruenasHostAndUser(t *testing.T) {
	if got := resolveTruenasHost("flag-host"); got != "flag-host" {
		t.Errorf("host flag ignored: %q", got)
	}
	t.Setenv("TRUENAS_HOST", "env-host")
	if got := resolveTruenasHost(""); got != "env-host" {
		t.Errorf("host env ignored: %q", got)
	}
	t.Setenv("TRUENAS_HOST", "")
	if got := resolveTruenasHost(""); got != "" {
		t.Errorf("integration should be off with nothing set, got %q", got)
	}

	t.Setenv("TRUENAS_USER", "env-user")
	if got := resolveTruenasUser(""); got != "env-user" {
		t.Errorf("user env ignored: %q", got)
	}
	t.Setenv("TRUENAS_USER", "")
	if got := resolveTruenasUser(""); got != "pademelon" {
		t.Errorf("user default = %q, want pademelon", got)
	}
}

func TestResolveImageURLAllowLAN(t *testing.T) {
	tests := []struct {
		name    string
		flag    bool
		env     string
		want    bool
		wantErr bool
	}{
		{name: "nothing set blocks the LAN", want: false},
		{name: "flag on", flag: true, want: true},
		{name: "env true", env: "true", want: true},
		{name: "env false beats a true flag", flag: true, env: "false", want: false},
		{name: "garbage env is an error", env: "lan", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PADAMELON_IMAGE_URL_ALLOW_LAN", tc.env)
			got, err := resolveImageURLAllowLAN(tc.flag)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Errorf("resolveImageURLAllowLAN = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestListenAddress checks the order for the listen address: the flag, then
// $PADAMELON_LISTEN, then the default. It also checks that the healthcheck
// probes the address from the variable.
func TestListenAddress(t *testing.T) {
	old := flag.CommandLine
	t.Cleanup(func() { flag.CommandLine = old })
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	listen := flag.String("listen", ":8088", "")
	resolve := func() string { return flagOrEnv("listen", *listen, "PADAMELON_LISTEN") }

	t.Setenv("PADAMELON_LISTEN", "")
	if got := resolve(); got != ":8088" {
		t.Errorf("default = %q, want :8088", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	t.Setenv("PADAMELON_LISTEN", addr)
	if got := resolve(); got != addr {
		t.Errorf("env = %q, want %q", got, addr)
	}
	if code := probe(resolve()); code != 0 {
		t.Errorf("probe of the env address = %d, want 0", code)
	}

	// The flag wins, also when its value is the default.
	if err := flag.Set("listen", ":8088"); err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got != ":8088" {
		t.Errorf("flag = %q, want :8088", got)
	}
}
