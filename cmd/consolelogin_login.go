package cmd

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/byteplus-sdk/byteplus-cli/util"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/credentials/clicreds"
)

const scopeAllAll = "Console:All:All"
const loginCacheDirectoryEnv = "BYTEPLUS_LOGIN_CACHE_DIRECTORY"
const defaultConsoleLoginRegion = "ap-southeast-1"
const consoleDeviceInfo = "Byteplus CLI"

var (
	consoleLoginOpenBrowser               = util.OpenBrowser
	consoleDeviceAuthorizationSleep       = sleepWithContext
	consoleDeviceAuthorizationCurrentTime = time.Now
)

// ConsoleLogin holds runtime state for the byteplus login flow.
type ConsoleLogin struct {
	Profile     string // profile name, default "default"
	Region      string
	NoBrowser   bool   // true = do not automatically open a browser during authorization
	EndpointURL string // default "https://signin.byteplus.com"
}

// LoginTokenCache represents the cached login token data persisted to disk.
type LoginTokenCache struct {
	LoginSession string          `json:"login_session"`
	AccessToken  json.RawMessage `json:"access_token"`
	RefreshToken string          `json:"refresh_token,omitempty"`
	IDToken      string          `json:"id_token,omitempty"`
	Scope        string          `json:"scope"`
	ClientID     string          `json:"client_id"`
	EndpointURL  string          `json:"endpoint_url,omitempty"`
	IssuedAt     string          `json:"issued_at"`
	ExpiresIn    int             `json:"expires_in"`
	TokenType    string          `json:"token_type"`
}

// ---------------------------------------------------------------------------
// Login orchestrates the full console login flow.
// ---------------------------------------------------------------------------

func (cl *ConsoleLogin) Login() error {
	// Apply defaults.
	if cl.Profile == "" {
		cl.Profile = "default"
	}

	if cl.EndpointURL == "" {
		cl.EndpointURL = "https://signin.byteplus.com"
	}

	// Load existing profile values from the in-memory runtime config first.
	cfg := runtimeConfig()
	if cfg == nil {
		cfg = &Configure{
			Profiles: make(map[string]*Profile),
		}
		setRuntimeConfig(cfg)
	}
	if cfg.Profiles == nil {
		cfg.Profiles = make(map[string]*Profile)
	}
	resolvedRegion, err := resolveConsoleLoginRegion(os.Stdin, os.Stdout, cl.Region)
	if err != nil {
		return fmt.Errorf("resolving login region: %w", err)
	}
	cl.Region = resolvedRegion

	oauthClient := NewConsoleOAuthClient(&ConsoleOAuthClientConfig{
		EndpointURL: cl.EndpointURL,
	})

	tokenResp, err := cl.deviceCodeAuthorize(context.Background(), oauthClient)
	if err != nil {
		return err
	}

	if _, err := ParseSTSCredentials(tokenResp.AccessToken); err != nil {
		return fmt.Errorf("parsing STS credentials: %w", err)
	}

	// 8. Extract login_session from id_token.
	loginSession, err := extractLoginSession(tokenResp.IDToken)
	if err != nil {
		return fmt.Errorf("extracting login session from id_token: %w", err)
	}

	// 9. Confirm replacement when the profile is already bound to another login_session.
	profile, exists := cfg.Profiles[cl.Profile]
	if !exists || profile == nil {
		disableSSL := false
		profile = &Profile{
			Name:       cl.Profile,
			DisableSSL: &disableSSL,
		}
	}
	if profile.LoginSession != "" && profile.LoginSession != loginSession {
		confirmed, err := confirmLoginSessionReplacement(os.Stdin, os.Stdout, cl.Profile, profile.LoginSession, loginSession)
		if err != nil {
			return fmt.Errorf("confirming login session replacement: %w", err)
		}
		if !confirmed {
			return fmt.Errorf("login canceled: existing login_session was not replaced")
		}
	}

	// 10. Cache the token to disk.
	accessTokenRaw := json.RawMessage(tokenResp.AccessToken)
	cache := &LoginTokenCache{
		LoginSession: loginSession,
		AccessToken:  accessTokenRaw,
		RefreshToken: tokenResp.RefreshToken,
		IDToken:      tokenResp.IDToken,
		Scope:        scopeAllAll,
		ClientID:     ConsoleClientIDCrossDevice,
		EndpointURL:  cl.EndpointURL,
		IssuedAt:     time.Now().UTC().Format(time.RFC3339),
		ExpiresIn:    tokenResp.ExpiresIn,
		TokenType:    tokenResp.TokenType,
	}
	if err := writeLoginCache(cache); err != nil {
		return fmt.Errorf("writing login cache: %w", err)
	}

	// 11. Update the CLI config profile.
	profile.Mode = ModeConsoleLogin
	if cl.Region != "" {
		profile.Region = cl.Region
	}
	profile.LoginSession = loginSession

	cfg.Profiles[cl.Profile] = profile
	if cfg.Current == "" {
		cfg.Current = cl.Profile
	}

	if err := WriteConfigToFile(cfg); err != nil {
		return fmt.Errorf("writing config: %w", err)
	}
	setRuntimeConfig(cfg)

	// 12. Print success message.
	fmt.Println("\nSuccessfully logged in!")
	fmt.Printf("Credentials cached for profile: %s\n", cl.Profile)
	issuedAt, _ := time.Parse(time.RFC3339, cache.IssuedAt)
	expiresAt := issuedAt.Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
	fmt.Printf("STS credentials expire at: %s\n", expiresAt.Local().Format("2006-01-02 15:04:05"))
	return nil
}

func (cl *ConsoleLogin) deviceCodeAuthorize(
	ctx context.Context,
	oauthClient *ConsoleOAuthClient,
) (*ConsoleTokenResponse, error) {
	authResp, err := oauthClient.StartDeviceAuthorization(ctx, &ConsoleDeviceAuthorizationRequest{
		ClientID:   ConsoleClientIDCrossDevice,
		Scope:      scopeAllAll,
		DeviceInfo: consoleDeviceInfo,
	})
	if err != nil {
		return nil, fmt.Errorf("starting device authorization: %w", err)
	}

	browserURL := strings.TrimSpace(authResp.VerificationURIComplete)
	if browserURL == "" {
		browserURL = authResp.VerificationURI
	}

	if cl.NoBrowser {
		fmt.Println("Browser will not be automatically opened.")
	} else {
		fmt.Println("Attempting to open your default browser.")
	}
	fmt.Println("Open the following URL to authorize this device:")
	fmt.Println()
	fmt.Println(authResp.VerificationURI)
	fmt.Println()
	fmt.Printf("Then enter the code:\n\n%s\n", authResp.UserCode)
	if authResp.VerificationURIComplete != "" && authResp.VerificationURIComplete != authResp.VerificationURI {
		fmt.Println()
		fmt.Println("Alternatively, open the following URL to prefill the code:")
		fmt.Println()
		fmt.Println(authResp.VerificationURIComplete)
	}
	fmt.Printf("This device code expires in %d seconds.\n", authResp.ExpiresIn)

	if !cl.NoBrowser {
		if err := consoleLoginOpenBrowser(browserURL); err != nil {
			fmt.Printf("Failed to open the browser automatically: %v\n", err)
		}
	}

	poll := newDeviceCodePollControl(authResp.Interval)
	deadline := consoleDeviceAuthorizationCurrentTime().Add(time.Duration(authResp.ExpiresIn) * time.Second)
	for {
		now := consoleDeviceAuthorizationCurrentTime()
		if !now.Before(deadline) {
			return nil, fmt.Errorf("device authorization timed out; please run 'bp login' again")
		}

		wait := poll.interval
		if remaining := deadline.Sub(now); wait > remaining {
			wait = remaining
		}
		if err := consoleDeviceAuthorizationSleep(ctx, wait); err != nil {
			return nil, fmt.Errorf("waiting for device authorization: %w", err)
		}
		if !consoleDeviceAuthorizationCurrentTime().Before(deadline) {
			return nil, fmt.Errorf("device authorization timed out; please run 'bp login' again")
		}

		// Poll with a single HTTP attempt: the loop itself owns the RFC 8628
		// interval / slow_down backpressure, so the transport-level retry must
		// not fire extra sub-second requests here.
		tokenResp, err := oauthClient.exchangeToken(ctx, &ConsoleTokenRequest{
			GrantType:  deviceCodeGrantType,
			DeviceCode: authResp.DeviceCode,
			ClientID:   ConsoleClientIDCrossDevice,
			Scope:      scopeAllAll,
		}, 1)
		if err == nil {
			return tokenResp, nil
		}
		if pollErr := poll.handleTokenError(err); pollErr != nil {
			return nil, pollErr
		}
	}
}

func confirmLoginSessionReplacement(input io.Reader, output io.Writer, profileName, currentLoginSession, newLoginSession string) (bool, error) {
	if currentLoginSession == "" || currentLoginSession == newLoginSession {
		return true, nil
	}
	if input == nil {
		return false, fmt.Errorf("nil input reader")
	}
	if output == nil {
		output = io.Discard
	}

	reader := bufio.NewReader(input)
	fmt.Fprintf(output, "Profile %q is currently using login_session %q.\n", profileName, currentLoginSession)
	fmt.Fprintf(output, "The new login would replace it with %q.\n", newLoginSession)
	fmt.Fprint(output, "Replace the existing login_session? [y/N]: ")

	response, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return false, err
	}

	answer := strings.ToLower(strings.TrimSpace(response))
	return answer == "y" || answer == "yes", nil
}

func resolveConsoleLoginRegion(input io.Reader, output io.Writer, commandRegion string) (string, error) {
	commandRegion = strings.TrimSpace(commandRegion)
	if commandRegion != "" {
		return commandRegion, nil
	}
	return promptForConsoleLoginRegion(input, output, defaultConsoleLoginRegion)
}

func promptForConsoleLoginRegion(input io.Reader, output io.Writer, defaultRegion string) (string, error) {
	if input == nil {
		return "", fmt.Errorf("nil input reader")
	}
	if output == nil {
		output = io.Discard
	}

	defaultRegion = strings.TrimSpace(defaultRegion)
	if defaultRegion == "" {
		defaultRegion = defaultConsoleLoginRegion
	}

	fmt.Fprintf(output, "Please enter region [%s]: ", defaultRegion)
	reader := bufio.NewReader(input)
	line, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}

	line = strings.TrimSpace(line)
	if line == "" {
		return defaultRegion, nil
	}
	return line, nil
}

// ---------------------------------------------------------------------------
// Cache management
// ---------------------------------------------------------------------------

func getLoginCacheDir() (string, error) {
	if customCacheDir := os.Getenv(loginCacheDirectoryEnv); customCacheDir != "" {
		if err := os.MkdirAll(customCacheDir, 0700); err != nil {
			return "", fmt.Errorf("creating custom cache directory %s: %w", customCacheDir, err)
		}
		return customCacheDir, nil
	}

	configDir, err := configFileDirFunc()
	if err != nil {
		return "", fmt.Errorf("getting config directory: %w", err)
	}
	cacheDir := filepath.Join(configDir, "login", "cache")
	if err := os.MkdirAll(cacheDir, 0700); err != nil {
		return "", fmt.Errorf("creating cache directory %s: %w", cacheDir, err)
	}
	return cacheDir, nil
}

func loginCacheFilePath(loginSession string) (string, error) {
	cacheDir, err := getLoginCacheDir()
	if err != nil {
		return "", err
	}
	h := sha1.New()
	h.Write([]byte(loginSession))
	name := fmt.Sprintf("%x.json", h.Sum(nil))
	return filepath.Join(cacheDir, name), nil
}

// writeLoginCache writes the token cache to disk with 0600 permissions,
// following the shared token cache protocol implemented by the SDK (cache lock
// + atomic replace), so it never races with SDK refresh write-backs.
func writeLoginCache(cache *LoginTokenCache) error {
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return fmt.Errorf("marshalling login cache: %w", err)
	}

	cachePath, err := loginCacheFilePath(cache.LoginSession)
	if err != nil {
		return err
	}
	if err := clicreds.SaveTokenCacheFile(cachePath, data); err != nil {
		return fmt.Errorf("writing login cache %s: %w", cachePath, err)
	}
	return nil
}

func readLoginCache(loginSession string) (*LoginTokenCache, error) {
	cachePath, err := loginCacheFilePath(loginSession)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(cachePath)
	if err != nil {
		return nil, fmt.Errorf("reading cache file %s: %w", cachePath, err)
	}

	var cache LoginTokenCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return nil, fmt.Errorf("parsing cache file %s: %w", cachePath, err)
	}
	return &cache, nil
}

func extractLoginSession(idToken string) (string, error) {
	if idToken == "" {
		return "", fmt.Errorf("id_token is empty")
	}

	parts := strings.Split(idToken, ".")
	if len(parts) < 2 {
		return "", fmt.Errorf("id_token does not have a valid JWT structure")
	}

	payload := parts[1]
	switch len(payload) % 4 {
	case 2:
		payload += "=="
	case 3:
		payload += "="
	}

	decoded, err := base64.URLEncoding.DecodeString(payload)
	if err != nil {
		return "", fmt.Errorf("base64-decoding JWT payload: %w", err)
	}

	var claims struct {
		TRN string `json:"trn"`
	}
	if err := json.Unmarshal(decoded, &claims); err != nil {
		return "", fmt.Errorf("parsing JWT payload JSON: %w", err)
	}
	if claims.TRN == "" {
		return "", fmt.Errorf("id_token JWT payload does not contain a \"trn\" claim")
	}
	return claims.TRN, nil
}

// warnLoginCachePersistError reports a failed write-back of a refreshed
// console-login token; the credentials themselves remain usable.
func warnLoginCachePersistError(err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(os.Stderr, "Warning: failed to update login cache: %v\n", err)
}

// warnSsoCachePersistError reports a failed write-back of a refreshed SSO
// access token; the credentials themselves remain usable.
func warnSsoCachePersistError(err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(os.Stderr, "Warning: failed to update SSO token cache: %v\n", err)
}
