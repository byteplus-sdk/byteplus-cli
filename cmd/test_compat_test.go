package cmd

import (
	"encoding/json"
	"io/ioutil"
	"os"
	"path/filepath"
	"testing"
)

func tempDirForTest(t *testing.T) string {
	t.Helper()

	dir, err := ioutil.TempDir("", "byteplus-cli-test-*")
	if err != nil {
		t.Fatalf("create temp dir: %v", err)
	}
	return dir
}

func setenvForTest(t *testing.T, key, value string) func() {
	t.Helper()

	oldValue, existed := os.LookupEnv(key)
	if err := os.Setenv(key, value); err != nil {
		t.Fatalf("set env %s: %v", key, err)
	}
	return func() {
		if existed {
			_ = os.Setenv(key, oldValue)
		} else {
			_ = os.Unsetenv(key)
		}
	}
}

func cleanupDirForTest(dir string) func() {
	return func() {
		if dir != "" {
			_ = os.RemoveAll(filepath.Clean(dir))
		}
	}
}

func unsetenvForTest(t *testing.T, key string) func() {
	t.Helper()

	oldValue, existed := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("unset env %s: %v", key, err)
	}
	return func() {
		if existed {
			_ = os.Setenv(key, oldValue)
		} else {
			_ = os.Unsetenv(key)
		}
	}
}

func withConfigDirForTest(dir string) func() {
	oldFunc := configFileDirFunc
	configFileDirFunc = func() (string, error) {
		return dir, nil
	}
	return func() {
		configFileDirFunc = oldFunc
	}
}

// persistConfigForTest writes cfg to a per-test config directory. Profile
// selection is delegated to the SDK, which reads the config file, so the
// on-disk config must match the in-memory one. The SDK CLI provider resolves its
// own config path (BYTEPLUS_CLI_CONFIG_FILE, else ~/.byteplus/config.json), so
// the variable is pointed at the same file, as in a default installation.
// A nil cfg leaves no config file.
func persistConfigForTest(t *testing.T, cfg *Configure) {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(withConfigDirForTest(dir))
	t.Setenv("BYTEPLUS_CLI_CONFIG_FILE", filepath.Join(dir, ConfigFile))
	if cfg == nil {
		return
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := ioutil.WriteFile(filepath.Join(dir, ConfigFile), data, 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

// TestMain keeps tests away from the real ~/.byteplus config directory.
func TestMain(m *testing.M) {
	dir, err := ioutil.TempDir("", "byteplus-cli-config-*")
	if err != nil {
		panic(err)
	}
	configFileDirFunc = func() (string, error) { return dir, nil }
	// Keep the SDK CLI provider away from the real ~/.byteplus/config.json.
	_ = os.Setenv("BYTEPLUS_CLI_CONFIG_FILE", filepath.Join(dir, ConfigFile))
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
