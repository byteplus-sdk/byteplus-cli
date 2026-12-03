package cmd

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/credentials/clicreds"
)

// clearCredentialEnvForTest isolates credential selection from the caller's environment.
func clearCredentialEnvForTest(t *testing.T) {
	t.Helper()
	for _, env := range []string{
		"BYTEPLUS_PROFILE", "BYTEPLUS_CLI_PROFILE", "BYTEPLUS_DISABLE_DEFAULT_CREDENTIALS",
		"BYTEPLUS_ACCESS_KEY", "BYTEPLUS_ACCESS_KEY_ID", "BYTEPLUS_SECRET_KEY", "BYTEPLUS_SECRET_ACCESS_KEY",
		"BYTEPLUS_SESSION_TOKEN", "BYTEPLUS_OIDC_TOKEN_FILE", "BYTEPLUS_OIDC_ROLE_TRN",
		"BYTEPLUS_REGION", "BYTEPLUS_LOGIN_CACHE_DIRECTORY", "BYTEPLUS_CLI_CONFIG_FILE",
	} {
		t.Setenv(env, "")
	}
}

func akTestProfile(name, region string) *Profile {
	return &Profile{Name: name, Mode: ModeAK, AccessKey: name + "-ak", SecretKey: name + "-sk", Region: region}
}

func newClientForTest(t *testing.T, cfg *Configure, args ...string) (*SdkClient, error) {
	t.Helper()
	c := NewContext()
	c.SetConfig(cfg)
	persistConfigForTest(t, cfg)
	if len(args) > 0 {
		if _, err := NewParser(args).ReadArgs(c); err != nil {
			t.Fatalf("ReadArgs: %v", err)
		}
	}
	return NewSimpleClient(c)
}

func clientAccessKey(t *testing.T, sdk *SdkClient) string {
	t.Helper()
	v, err := sdk.Config.Credentials.Get()
	if err != nil {
		t.Fatalf("Credentials.Get: %v", err)
	}
	return v.AccessKeyID
}

func TestNewSimpleClientSelectedProfileIgnoresEnvAccessKey(t *testing.T) {
	clearCredentialEnvForTest(t)
	t.Setenv("BYTEPLUS_ACCESS_KEY", "env-ak")
	t.Setenv("BYTEPLUS_SECRET_KEY", "env-sk")
	cfg := &Configure{Current: "cur", Profiles: map[string]*Profile{
		"cur":  akTestProfile("cur", "cn-beijing"),
		"prod": akTestProfile("prod", "cn-shanghai"),
	}}

	sdk, err := newClientForTest(t, cfg)
	if err != nil {
		t.Fatalf("NewSimpleClient: %v", err)
	}
	if got := clientAccessKey(t, sdk); got != "cur-ak" {
		t.Fatalf("access key = %q, want current profile cur-ak", got)
	}

	sdk, err = newClientForTest(t, cfg, "---profile", "prod")
	if err != nil {
		t.Fatalf("NewSimpleClient: %v", err)
	}
	if got := clientAccessKey(t, sdk); got != "prod-ak" || *sdk.Config.Region != "cn-shanghai" {
		t.Fatalf("access key/region = %q/%q, want prod-ak/cn-shanghai", got, *sdk.Config.Region)
	}
}

func TestNewSimpleClientEnvProfileOrder(t *testing.T) {
	clearCredentialEnvForTest(t)
	cfg := &Configure{Profiles: map[string]*Profile{
		"p1": akTestProfile("p1", "cn-beijing"),
		"p2": akTestProfile("p2", "cn-shanghai"),
	}}
	t.Setenv("BYTEPLUS_PROFILE", "p1")
	t.Setenv("BYTEPLUS_CLI_PROFILE", "p2")
	sdk, err := newClientForTest(t, cfg)
	if err != nil || clientAccessKey(t, sdk) != "p1-ak" {
		t.Fatalf("BYTEPLUS_PROFILE should win: err=%v", err)
	}

	t.Setenv("BYTEPLUS_PROFILE", "")
	sdk, err = newClientForTest(t, cfg)
	if err != nil || clientAccessKey(t, sdk) != "p2-ak" {
		t.Fatalf("BYTEPLUS_CLI_PROFILE should be used: err=%v", err)
	}

	// config.current wins over env profile variables.
	cfg.Current = "p2"
	t.Setenv("BYTEPLUS_PROFILE", "p1")
	name, source, profile, err := selectInvocationProfile(func() *Context {
		c := NewContext()
		c.SetConfig(cfg)
		persistConfigForTest(t, cfg)
		return c
	}())
	if err != nil || name != "p2" || source != "current" || profile == nil {
		t.Fatalf("selection = %q/%q/%v/%v, want p2 from current", name, source, profile, err)
	}
}

func TestNewSimpleClientMissingCurrentUsesDefaultChain(t *testing.T) {
	clearCredentialEnvForTest(t)
	t.Setenv("BYTEPLUS_ACCESS_KEY", "env-ak")
	t.Setenv("BYTEPLUS_SECRET_KEY", "env-sk")
	t.Setenv("BYTEPLUS_REGION", "cn-beijing")
	// current points at a missing profile: env profile variables are not
	// consulted and the default chain is used without error.
	t.Setenv("BYTEPLUS_PROFILE", "envp")
	cfg := &Configure{Current: "gone", Profiles: map[string]*Profile{"envp": akTestProfile("envp", "cn-shanghai")}}

	sdk, err := newClientForTest(t, cfg)
	if err != nil {
		t.Fatalf("NewSimpleClient: %v", err)
	}
	if got := clientAccessKey(t, sdk); got != "env-ak" {
		t.Fatalf("access key = %q, want env-ak from default chain", got)
	}
}

func TestNewSimpleClientNilConfigIgnoresProfileFlag(t *testing.T) {
	clearCredentialEnvForTest(t)
	t.Setenv("BYTEPLUS_ACCESS_KEY", "env-ak")
	t.Setenv("BYTEPLUS_SECRET_KEY", "env-sk")
	t.Setenv("BYTEPLUS_REGION", "cn-beijing")

	sdk, err := newClientForTest(t, nil, "---profile", "missing")
	if err != nil {
		t.Fatalf("NewSimpleClient with nil config should ignore ---profile, got: %v", err)
	}
	if got := clientAccessKey(t, sdk); got != "env-ak" {
		t.Fatalf("access key = %q, want env-ak", got)
	}
}

// Business commands refresh an expired console-login token through the SDK and
// write it back to the shared token cache, keeping unknown fields.
func TestNewSimpleClientConsoleLoginRefreshWritesBackCache(t *testing.T) {
	clearCredentialEnvForTest(t)
	newCreds := STSCredentials{AccessKeyID: "ak-new", SecretAccessKey: "sk-new", SessionToken: "st-new"}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ConsoleTokenResponse{
			AccessToken:  string(mustMarshalAccessToken(t, newCreds)),
			TokenType:    "sts",
			ExpiresIn:    900,
			RefreshToken: "refresh-new",
		})
	}))
	defer server.Close()

	cfg := &Configure{Current: "default", Profiles: map[string]*Profile{
		"default": {Name: "default", Mode: ModeConsoleLogin, LoginSession: "sess", Region: "cn-beijing"},
	}}
	c := NewContext()
	c.SetConfig(cfg)
	persistConfigForTest(t, cfg)

	if err := writeLoginCache(&LoginTokenCache{
		LoginSession: "sess",
		AccessToken:  mustMarshalAccessToken(t, STSCredentials{AccessKeyID: "ak-old", SecretAccessKey: "sk-old", SessionToken: "st-old"}),
		RefreshToken: "refresh-old",
		ClientID:     ConsoleClientIDSameDevice,
		Scope:        scopeAllAll,
		EndpointURL:  server.URL,
		IssuedAt:     time.Now().UTC().Add(-time.Hour).Format(time.RFC3339),
		ExpiresIn:    900,
		TokenType:    "sts",
	}); err != nil {
		t.Fatalf("write login cache: %v", err)
	}
	cachePath, err := loginCacheFilePath("sess")
	if err != nil {
		t.Fatal(err)
	}
	// Add a field bp does not know about; the write-back must keep it.
	data, _ := os.ReadFile(cachePath)
	data = []byte(strings.Replace(string(data), "{", `{"unknown_field":"keep",`, 1))
	if err := os.WriteFile(cachePath, data, 0600); err != nil {
		t.Fatal(err)
	}

	sdk, err := NewSimpleClient(c)
	if err != nil {
		t.Fatalf("NewSimpleClient: %v", err)
	}
	if got := clientAccessKey(t, sdk); got != "ak-new" || calls != 1 {
		t.Fatalf("access key = %q after %d refresh calls, want ak-new after 1", got, calls)
	}

	var cached map[string]interface{}
	data, _ = os.ReadFile(cachePath)
	if err := json.Unmarshal(data, &cached); err != nil {
		t.Fatal(err)
	}
	if cached["refresh_token"] != "refresh-new" || cached["unknown_field"] != "keep" {
		t.Fatalf("cache not written back as expected: %s", data)
	}

	// A second command reuses the written-back token without refreshing.
	if _, err := NewSimpleClient(c); err != nil || calls != 1 {
		t.Fatalf("second NewSimpleClient: err=%v refresh calls=%d, want reuse", err, calls)
	}
}

// routeTransport answers requests in-process with handler instead of the network.
type routeTransport struct{ handler http.Handler }

func (rt routeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	rt.handler.ServeHTTP(rec, r)
	return rec.Result(), nil
}

// Business commands with an SSO profile refresh an expired SSO access token
// through the SDK, write it back to the SSO token cache (keeping unknown
// fields), and fetch role STS credentials; the next command reuses the token.
// The cache omits client_secret_expires_at, which bp treats as "never expires".
func TestNewSimpleClientSsoRefreshWritesBackCache(t *testing.T) {
	clearCredentialEnvForTest(t)
	var oauthCalls, portalCalls int
	oldTransport := http.DefaultTransport
	http.DefaultTransport = routeTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Host, "cloudidentity-oauth."):
			oauthCalls++
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"access_token": "sso-at-new", "token_type": "Bearer", "expires_in": 3600,
			})
		case strings.HasPrefix(r.URL.Host, "cloudidentity-portal."):
			portalCalls++
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"ResponseMetadata": map[string]interface{}{"RequestId": "req", "Action": "GetRoleCredentials"},
				"Result": map[string]interface{}{"RoleCredentials": map[string]interface{}{
					"AccessKeyId": "sso-ak", "SecretAccessKey": "sso-sk", "SessionToken": "sso-st",
					"Expiration": time.Now().Add(time.Hour).UnixMilli(),
				}},
			})
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	const startURL = "https://example.byteplus.com/start"
	cfg := &Configure{
		Current: "sso",
		Profiles: map[string]*Profile{"sso": {
			Name: "sso", Mode: ModeSSO, SsoSessionName: "s", AccountId: "1001", RoleName: "Dev", Region: "ap-southeast-1",
		}},
		SsoSession: map[string]*SsoSession{"s": {Name: "s", StartURL: startURL, Region: "ap-southeast-1"}},
	}
	c := NewContext()
	c.SetConfig(cfg)
	persistConfigForTest(t, cfg)

	cachePath := clicreds.SsoTokenCachePath(filepath.Join(filepath.Dir(os.Getenv("BYTEPLUS_CLI_CONFIG_FILE")), "sso", "cache"), startURL, "s")
	if err := os.MkdirAll(filepath.Dir(cachePath), 0700); err != nil {
		t.Fatal(err)
	}
	cache := fmt.Sprintf(`{"start_url":%q,"session_name":"s","access_token":"sso-at-old","expires_at":%q,`+
		`"client_id":"cid","client_secret":"csec","refresh_token":"sso-rt","region":"ap-southeast-1","unknown_field":"keep"}`,
		startURL, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339))
	if err := os.WriteFile(cachePath, []byte(cache), 0600); err != nil {
		t.Fatal(err)
	}

	sdk, err := NewSimpleClient(c)
	if err != nil {
		t.Fatalf("NewSimpleClient: %v", err)
	}
	if got := clientAccessKey(t, sdk); got != "sso-ak" || oauthCalls != 1 || portalCalls != 1 {
		t.Fatalf("access key = %q, oauth calls = %d, portal calls = %d", got, oauthCalls, portalCalls)
	}

	var cached map[string]interface{}
	data, _ := os.ReadFile(cachePath)
	if err := json.Unmarshal(data, &cached); err != nil {
		t.Fatal(err)
	}
	if cached["access_token"] != "sso-at-new" || cached["refresh_token"] != "sso-rt" || cached["unknown_field"] != "keep" {
		t.Fatalf("SSO cache not written back as expected: %s", data)
	}

	// The next command reuses the written-back access token without refreshing.
	sdk, err = NewSimpleClient(c)
	if err != nil {
		t.Fatalf("second NewSimpleClient: %v", err)
	}
	if got := clientAccessKey(t, sdk); got != "sso-ak" || oauthCalls != 1 || portalCalls != 2 {
		t.Fatalf("second command: access key = %q, oauth calls = %d, portal calls = %d", got, oauthCalls, portalCalls)
	}
}

func TestCachePersistWarningsNameCache(t *testing.T) {
	capture := func(warn func(error), err error) string {
		r, w, _ := os.Pipe()
		old := os.Stderr
		os.Stderr = w
		warn(err)
		os.Stderr = old
		_ = w.Close()
		data, _ := ioutil.ReadAll(r)
		return string(data)
	}
	if got := capture(warnSsoCachePersistError, fmt.Errorf("disk full")); got != "Warning: failed to update SSO token cache: disk full\n" {
		t.Fatalf("SSO warning = %q", got)
	}
	if got := capture(warnLoginCachePersistError, fmt.Errorf("disk full")); got != "Warning: failed to update login cache: disk full\n" {
		t.Fatalf("console-login warning = %q", got)
	}
	if got := capture(warnSsoCachePersistError, nil); got != "" {
		t.Fatalf("nil error should not warn, got %q", got)
	}
}

// Parity with HEAD: bp selects the profile from its own config file
// (~/.byteplus/config.json) but builds the CLI provider with an empty config
// path, so the SDK resolves BYTEPLUS_CLI_CONFIG_FILE for the credentials.
func TestNewSimpleClientProviderHonorsCliConfigFileEnv(t *testing.T) {
	clearCredentialEnvForTest(t)
	cfg := &Configure{Current: "p", Profiles: map[string]*Profile{"p": akTestProfile("p", "cn-beijing")}}

	other := &Configure{Current: "p", Profiles: map[string]*Profile{"p": {Name: "p", Mode: ModeAK, AccessKey: "env-file-ak", SecretKey: "env-file-sk"}}}
	data, err := json.Marshal(other)
	if err != nil {
		t.Fatal(err)
	}
	otherPath := filepath.Join(t.TempDir(), "other-config.json")
	if err := os.WriteFile(otherPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	c := NewContext()
	c.SetConfig(cfg)
	persistConfigForTest(t, cfg)
	t.Setenv("BYTEPLUS_CLI_CONFIG_FILE", otherPath)

	sdk, err := NewSimpleClient(c)
	if err != nil {
		t.Fatalf("NewSimpleClient: %v", err)
	}
	if got := clientAccessKey(t, sdk); got != "env-file-ak" {
		t.Fatalf("access key = %q, want env-file-ak (HEAD behavior: provider resolves BYTEPLUS_CLI_CONFIG_FILE)", got)
	}
	if *sdk.Config.Region != "cn-beijing" {
		t.Fatalf("region = %q, want cn-beijing from the CLI config", *sdk.Config.Region)
	}
}
