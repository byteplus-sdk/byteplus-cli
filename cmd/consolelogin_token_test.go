package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func withTestConfigDir(t *testing.T) string {
	t.Helper()

	tmpDir := t.TempDir()
	oldFunc := configFileDirFunc
	configFileDirFunc = func() (string, error) {
		return tmpDir, nil
	}
	t.Cleanup(func() {
		configFileDirFunc = oldFunc
	})

	return tmpDir
}

// consoleLoginCredsViaClient resolves the "default" profile of cfg the way
// business commands do: through NewSimpleClient, which delegates reading,
// refreshing and writing back the login cache to the SDK. cfg is written to the
// current test config directory so the SDK sees the same config and cache.
func consoleLoginCredsViaClient(t *testing.T, cfg *Configure) (*STSCredentials, error) {
	t.Helper()
	cfg.Current = "default"
	if cfg.Profiles["default"].Region == "" {
		cfg.Profiles["default"].Region = "ap-southeast-1"
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	dir, err := configFileDirFunc()
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, ConfigFile)
	if err := os.WriteFile(configPath, data, 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	// Default installation: the SDK provider reads the same config file.
	t.Setenv("BYTEPLUS_CLI_CONFIG_FILE", configPath)
	c := NewContext()
	c.SetConfig(cfg)
	sdk, err := NewSimpleClient(c)
	if err != nil {
		return nil, err
	}
	v, err := sdk.Config.Credentials.Get()
	if err != nil {
		return nil, err
	}
	return &STSCredentials{AccessKeyID: v.AccessKeyID, SecretAccessKey: v.SecretAccessKey, SessionToken: v.SessionToken}, nil
}

func mustMarshalAccessToken(t *testing.T, creds STSCredentials) json.RawMessage {
	t.Helper()

	data, err := json.Marshal(creds)
	if err != nil {
		t.Fatalf("marshal access token: %v", err)
	}
	return json.RawMessage(data)
}

func TestNewSimpleClientConsoleLoginReturnsCachedCredentialsWhenStillValid(t *testing.T) {
	withTestConfigDir(t)

	cfg := &Configure{
		Profiles: map[string]*Profile{
			"default": {
				Name:         "default",
				Mode:         ModeConsoleLogin,
				LoginSession: "valid-session",
			},
		},
	}

	expected := STSCredentials{
		AccessKeyID:     "ak-valid",
		SecretAccessKey: "sk-valid",
		SessionToken:    "st-valid",
	}

	cache := &LoginTokenCache{
		LoginSession: "valid-session",
		AccessToken:  mustMarshalAccessToken(t, expected),
		RefreshToken: "refresh-token",
		ClientID:     ConsoleClientIDSameDevice,
		Scope:        scopeAllAll,
		IssuedAt:     time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339),
		ExpiresIn:    900,
		TokenType:    "sts",
	}
	if err := writeLoginCache(cache); err != nil {
		t.Fatalf("write login cache: %v", err)
	}

	creds, err := consoleLoginCredsViaClient(t, cfg)
	if err != nil {
		t.Fatalf("NewSimpleClient credentials returned error: %v", err)
	}

	if *creds != expected {
		t.Fatalf("credentials = %+v, want %+v", *creds, expected)
	}
}

func TestLoginCacheDirUsesCustomDirectoryEnv(t *testing.T) {
	customDir := filepath.Join(t.TempDir(), "custom-cache")
	t.Setenv(loginCacheDirectoryEnv, customDir)

	oldFunc := configFileDirFunc
	configFileDirFunc = func() (string, error) {
		return "", os.ErrPermission
	}
	t.Cleanup(func() {
		configFileDirFunc = oldFunc
	})

	cacheDir, err := getLoginCacheDir()
	if err != nil {
		t.Fatalf("getLoginCacheDir returned error: %v", err)
	}
	if cacheDir != customDir {
		t.Fatalf("cache dir = %q, want custom dir %q", cacheDir, customDir)
	}
	if info, err := os.Stat(customDir); err != nil {
		t.Fatalf("custom cache dir was not created: %v", err)
	} else if !info.IsDir() {
		t.Fatalf("custom cache path %q is not a directory", customDir)
	}
}

func TestNewSimpleClientConsoleLoginRefreshesExpiredCredentials(t *testing.T) {
	configDir := withTestConfigDir(t)

	cfg := &Configure{
		Profiles: map[string]*Profile{
			"default": {
				Name:         "default",
				Mode:         ModeConsoleLogin,
				LoginSession: "expired-session",
			},
		},
	}

	oldCreds := STSCredentials{
		AccessKeyID:     "ak-old",
		SecretAccessKey: "sk-old",
		SessionToken:    "st-old",
	}
	newCreds := STSCredentials{
		AccessKeyID:     "ak-new",
		SecretAccessKey: "sk-new",
		SessionToken:    "st-new",
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != consoleTokenPath {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		if got := r.Form.Get("grant_type"); got != "refresh_token" {
			t.Fatalf("grant_type = %q, want refresh_token", got)
		}
		if got := r.Form.Get("refresh_token"); got != "refresh-old" {
			t.Fatalf("refresh_token = %q, want refresh-old", got)
		}

		resp := ConsoleTokenResponse{
			AccessToken:  string(mustMarshalAccessToken(t, newCreds)),
			TokenType:    "sts",
			ExpiresIn:    900,
			RefreshToken: "refresh-new",
			IDToken:      "new-id-token",
			Scope:        scopeAllAll,
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	}))
	defer server.Close()

	cache := &LoginTokenCache{
		LoginSession: "expired-session",
		AccessToken:  mustMarshalAccessToken(t, oldCreds),
		RefreshToken: "refresh-old",
		ClientID:     ConsoleClientIDSameDevice,
		Scope:        scopeAllAll,
		EndpointURL:  server.URL,
		IssuedAt:     time.Now().UTC().Add(-20 * time.Minute).Format(time.RFC3339),
		ExpiresIn:    900,
		TokenType:    "sts",
	}
	if err := writeLoginCache(cache); err != nil {
		t.Fatalf("write login cache: %v", err)
	}

	creds, err := consoleLoginCredsViaClient(t, cfg)
	if err != nil {
		t.Fatalf("NewSimpleClient credentials returned error: %v", err)
	}
	if *creds != newCreds {
		t.Fatalf("credentials = %+v, want %+v", *creds, newCreds)
	}

	cachePath, err := loginCacheFilePath("expired-session")
	if err != nil {
		t.Fatalf("loginCacheFilePath: %v", err)
	}
	if !strings.HasPrefix(cachePath, configDir) {
		t.Fatalf("cache path %q not under test config dir %q", cachePath, configDir)
	}

	data, err := os.ReadFile(filepath.Clean(cachePath))
	if err != nil {
		t.Fatalf("read refreshed cache: %v", err)
	}
	var refreshed LoginTokenCache
	if err := json.Unmarshal(data, &refreshed); err != nil {
		t.Fatalf("unmarshal refreshed cache: %v", err)
	}
	var refreshedCreds STSCredentials
	if err := json.Unmarshal(refreshed.AccessToken, &refreshedCreds); err != nil {
		t.Fatalf("unmarshal refreshed access token: %v", err)
	}
	if refreshedCreds != newCreds {
		t.Fatalf("cached credentials = %+v, want %+v", refreshedCreds, newCreds)
	}
	if refreshed.RefreshToken != "refresh-new" {
		t.Fatalf("cached refresh token = %q, want refresh-new", refreshed.RefreshToken)
	}
}

// Caches written by the removed authorization code flow carry the legacy
// same-device client ID. Refresh has to replay whatever the cache holds,
// because signin binds each refresh_token to the client that issued it.
func TestNewSimpleClientConsoleLoginRefreshesLegacyCacheClientIDs(t *testing.T) {
	cases := []struct {
		name     string
		clientID string
	}{
		{name: "legacy authorization code cache", clientID: ConsoleClientIDSameDevice},
		{name: "device code cache", clientID: ConsoleClientIDCrossDevice},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			withTestConfigDir(t)

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Fatalf("ParseForm: %v", err)
				}
				if got := r.Form.Get("client_id"); got != tc.clientID {
					t.Fatalf("refresh client_id = %q, want %q from the cache", got, tc.clientID)
				}
				if got := r.Form.Get("client_secret"); got != "" {
					t.Fatalf("client_secret = %q, want empty for a public client", got)
				}

				resp := ConsoleTokenResponse{
					AccessToken: string(mustMarshalAccessToken(t, STSCredentials{
						AccessKeyID:     "ak-new",
						SecretAccessKey: "sk-new",
						SessionToken:    "st-new",
					})),
					TokenType:    "sts",
					ExpiresIn:    900,
					RefreshToken: "refresh-new",
					Scope:        scopeAllAll,
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(resp); err != nil {
					t.Fatalf("encode response: %v", err)
				}
			}))
			defer server.Close()

			loginSession := "legacy-session"
			cache := &LoginTokenCache{
				LoginSession: loginSession,
				AccessToken: mustMarshalAccessToken(t, STSCredentials{
					AccessKeyID:     "ak-old",
					SecretAccessKey: "sk-old",
					SessionToken:    "st-old",
				}),
				RefreshToken: "refresh-old",
				ClientID:     tc.clientID,
				Scope:        scopeAllAll,
				EndpointURL:  server.URL,
				IssuedAt:     time.Now().UTC().Add(-20 * time.Minute).Format(time.RFC3339),
				ExpiresIn:    900,
				TokenType:    "sts",
			}
			if err := writeLoginCache(cache); err != nil {
				t.Fatalf("write login cache: %v", err)
			}

			cfg := &Configure{Profiles: map[string]*Profile{
				"default": {Name: "default", Mode: ModeConsoleLogin, LoginSession: loginSession},
			}}
			creds, err := consoleLoginCredsViaClient(t, cfg)
			if err != nil {
				t.Fatalf("NewSimpleClient credentials returned error: %v", err)
			}
			if creds.AccessKeyID != "ak-new" {
				t.Fatalf("access key = %q, want refreshed ak-new", creds.AccessKeyID)
			}

			refreshed, err := readLoginCache(loginSession)
			if err != nil {
				t.Fatalf("read refreshed cache: %v", err)
			}
			if refreshed.ClientID != tc.clientID {
				t.Fatalf("cached client_id = %q, want %q; refresh must not rewrite it", refreshed.ClientID, tc.clientID)
			}
		})
	}
}

func TestNewSimpleClientConsoleLoginReturnsHelpfulErrorWhenRefreshFails(t *testing.T) {
	withTestConfigDir(t)

	cfg := &Configure{
		Profiles: map[string]*Profile{
			"default": {
				Name:         "default",
				Mode:         ModeConsoleLogin,
				LoginSession: "expired-session",
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"refresh token expired"}`))
	}))
	defer server.Close()

	cache := &LoginTokenCache{
		LoginSession: "expired-session",
		AccessToken: mustMarshalAccessToken(t, STSCredentials{
			AccessKeyID:     "ak-old",
			SecretAccessKey: "sk-old",
			SessionToken:    "st-old",
		}),
		RefreshToken: "refresh-old",
		ClientID:     ConsoleClientIDSameDevice,
		Scope:        scopeAllAll,
		EndpointURL:  server.URL,
		IssuedAt:     time.Now().UTC().Add(-20 * time.Minute).Format(time.RFC3339),
		ExpiresIn:    900,
		TokenType:    "sts",
	}
	if err := writeLoginCache(cache); err != nil {
		t.Fatalf("write login cache: %v", err)
	}

	_, err := consoleLoginCredsViaClient(t, cfg)
	if err == nil {
		t.Fatal("expected refresh failure, got nil")
	}
	if !strings.Contains(err.Error(), "failed to refresh session token") {
		t.Fatalf("error %q does not contain expected refresh failure message", err)
	}
	if !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("error %q does not contain upstream oauth error details", err)
	}
}
