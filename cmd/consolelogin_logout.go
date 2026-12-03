package cmd

import (
	"fmt"
	"os"

	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/credentials/clicreds"
)

// ConsoleLogout holds runtime state for the byteplus logout flow.
type ConsoleLogout struct {
	Profile string // profile name, default "default"
	All     bool   // true = clear all login caches
}

// ---------------------------------------------------------------------------
// Logout orchestrates the full console logout flow.
// This is a purely local file-cleanup operation — no network requests are made.
// ---------------------------------------------------------------------------

func (cl *ConsoleLogout) Logout() error {
	if cl.All {
		return cl.logoutAll()
	}
	return cl.logoutSingleProfile()
}

func (cl *ConsoleLogout) logoutSingleProfile() error {
	cfg := runtimeConfig()
	if cfg == nil || cfg.Profiles == nil {
		return fmt.Errorf("no configuration found; nothing to log out")
	}

	profileName := cl.Profile
	if profileName == "" {
		profileName = "default"
	}

	profile, ok := cfg.Profiles[profileName]
	if !ok || profile == nil {
		return fmt.Errorf("profile %q not found in configuration", profileName)
	}

	if profile.Mode != ModeConsoleLogin {
		return fmt.Errorf(
			"profile %q is using %q mode, not %q mode. "+
				"Only console-login profiles can be logged out with this command",
			profileName,
			profile.Mode,
			ModeConsoleLogin,
		)
	}

	if profile.LoginSession == "" {
		fmt.Printf("Profile %q does not have an active login session. Nothing to do.\n", profileName)
		return nil
	}

	if err := removeLoginCache(profile.LoginSession); err != nil {
		return fmt.Errorf("removing cached token for profile %q: %w", profileName, err)
	}

	profile.LoginSession = ""
	cfg.Profiles[profileName] = profile

	if err := WriteConfigToFile(cfg); err != nil {
		return fmt.Errorf("updating config after logout: %w", err)
	}
	setRuntimeConfig(cfg)

	fmt.Printf("Successfully logged out of profile %q.\n", profileName)
	printPostLogoutHint()
	return nil
}

func (cl *ConsoleLogout) logoutAll() error {
	cfg := runtimeConfig()
	if cfg == nil || cfg.Profiles == nil {
		fmt.Println("No configuration found; nothing to log out.")
		return nil
	}

	deletedCount := 0
	var firstErr error

	for name, profile := range cfg.Profiles {
		if profile == nil || profile.Mode != ModeConsoleLogin || profile.LoginSession == "" {
			continue
		}

		if err := removeLoginCache(profile.LoginSession); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to remove cache for profile %q: %v\n", name, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}

		profile.LoginSession = ""
		deletedCount++
		fmt.Printf("  Logged out profile %q\n", name)
	}

	if err := WriteConfigToFile(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to update config after logout: %v\n", err)
	} else {
		setRuntimeConfig(cfg)
	}

	if deletedCount > 0 {
		fmt.Printf("\nSuccessfully logged out %d console-login profile(s).\n", deletedCount)
		printPostLogoutHint()
	} else {
		fmt.Println("No console-login profiles with active sessions found. Nothing to do.")
	}

	return firstErr
}

func removeLoginCache(loginSession string) error {
	cachePath, err := loginCacheFilePath(loginSession)
	if err != nil {
		return fmt.Errorf("resolving cache file path: %w", err)
	}

	if err := clicreds.RemoveTokenCacheFile(cachePath); err != nil {
		return fmt.Errorf("removing %s: %w", cachePath, err)
	}
	return nil
}

func printPostLogoutHint() {
	fmt.Println()
	fmt.Println("Note: Local cache has been removed for future CLI sessions.")
	fmt.Println("Already-running tools that loaded temporary STS credentials before logout")
	fmt.Println("may continue to use them until those credentials expire.")
}
