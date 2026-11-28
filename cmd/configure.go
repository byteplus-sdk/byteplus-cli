/*
 * // Copyright (c) 2024 Bytedance Ltd. and/or its affiliates
 * //
 * // Licensed under the Apache License, Version 2.0 (the "License");
 * // you may not use this file except in compliance with the License.
 * // You may obtain a copy of the License at
 * //
 * //	http://www.apache.org/licenses/LICENSE-2.0
 * //
 * // Unless required by applicable law or agreed to in writing, software
 * // distributed under the License is distributed on an "AS IS" BASIS,
 * // WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * // See the License for the specific language governing permissions and
 * // limitations under the License.
 */

package cmd

// Copyright 2023 Byteplus.  All Rights Reserved.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/byteplus-sdk/byteplus-cli/util"
)

var (
	configFileMu sync.Mutex
	// configFileDirFunc 是配置目录获取函数的注入点。
	// 生产环境固定使用 util.GetConfigFileDir；单测会替换为临时目录，避免读写真实 ~/.byteplus。
	configFileDirFunc = util.GetConfigFileDir
)

// 定义模式枚举常量
const (
	ModeSSO          = "sso"
	ModeAK           = "ak"
	ModeConsoleLogin = "console-login"
	ModeIamRole      = "iamrole"
	ModeOIDC         = "oidc"
	ModeEcsRole      = "ecsrole"

	ConfigFile = "config.json"
)

const (
	// maskedConfigValue replaces a value that is fully masked.
	maskedConfigValue = "***MASKED***"

	// maskedConfigPadding is the fixed number of asterisks printed when a value is
	// partially masked. It does not depend on the real length, so the output never
	// reveals how long the original value is.
	maskedConfigPadding = 16
)

// modeLegacyRamRoleArn is the earlier name of ModeIamRole. It is still accepted
// so that existing profiles and scripts keep working, but help, docs and error
// messages only show ModeIamRole.
const modeLegacyRamRoleArn = "ramrolearn"

// normalizeProfileMode returns the trimmed, lower-case mode and maps the legacy
// name of the IAM role mode to ModeIamRole. It is only used for
// comparison and display; configure set stores the mode exactly as given so a
// newer bp never rewrites existing profiles.
func normalizeProfileMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case modeLegacyRamRoleArn:
		return ModeIamRole
	}
	return mode
}

// maskRule describes how a profile field is hidden when `configure get/list`
// prints a profile.
type maskRule struct {
	// Field is the JSON key of the profile field, for example "secret-key".
	Field string
	// KeepLast is the number of trailing characters left visible. 0 masks the
	// whole value.
	KeepLast int
}

// profileMaskRules lists the profile fields that are masked by default.
// To mask another field, append a rule here and choose how many trailing
// characters, if any, stay visible.
var profileMaskRules = []maskRule{
	{Field: "secret-key", KeepLast: 0},
	{Field: "session-token", KeepLast: 0},
	{Field: "access-key", KeepLast: 4},
}

type Configure struct {
	Current     string                 `json:"current"`
	Profiles    map[string]*Profile    `json:"profiles"`
	EnableColor bool                   `json:"enableColor"`
	SsoSession  map[string]*SsoSession `json:"sso-session"`
}

type Profile struct {
	Name             string `json:"name"`
	Mode             string `json:"mode"`
	AccessKey        string `json:"access-key"`
	SecretKey        string `json:"secret-key"`
	Region           string `json:"region"`
	Endpoint         string `json:"endpoint"`
	EndpointResolver string `json:"endpoint-resolver,omitempty"`
	HTTPProxy        string `json:"http-proxy,omitempty"`
	HTTPSProxy       string `json:"https-proxy,omitempty"`
	UseDualStack     *bool  `json:"use-dual-stack,omitempty"`
	SessionToken     string `json:"session-token"`
	DisableSSL       *bool  `json:"disable-ssl"`
	SsoSessionName   string `json:"sso-session-name,omitempty"`
	AccountId        string `json:"account-id"`
	RoleName         string `json:"role-name"`
	StsExpiration    int64  `json:"sts-expiration"`
	OidcTokenFile    string `json:"oidc-token-file,omitempty"`
	RoleTrn          string `json:"role-trn,omitempty"`
	LoginSession     string `json:"login-session,omitempty"`
}

type SsoSession struct {
	Name               string   `json:"name"`
	StartURL           string   `json:"start-url"`
	Region             string   `json:"region"`
	RegistrationScopes []string `json:"registration-scopes,omitempty"`
}

// LoadConfig from CONFIG_FILE_DIR(default ~/.byteplus)
func LoadConfig() *Configure {
	cfg, _ := loadConfig()
	return cfg
}

// Keep configuration values out of error text while preserving the cause.
type configLoadError struct {
	operation string
	path      string
	err       error
}

// Error names the file but omits parser details that may contain
// configuration values.
func (e *configLoadError) Error() string {
	if e.path == "" {
		return "failed to " + e.operation + " configuration"
	}
	return "failed to " + e.operation + " configuration file " + e.path
}

func (e *configLoadError) Unwrap() error {
	return e.err
}

// loadConfig returns (nil, nil) when the config file is absent or empty.
// Older releases created an empty config.json on every start, so an empty
// file means "not configured yet" rather than a damaged configuration.
func loadConfig() (*Configure, error) {
	configFileMu.Lock()
	defer configFileMu.Unlock()

	configFileDir, err := configFileDirFunc()
	if err != nil {
		return nil, &configLoadError{operation: "locate", err: err}
	}

	// Reading must not create the directory or the file: read-only commands
	// such as --help load the config on startup. WriteConfigToFile creates both.
	_ = os.Chmod(configFileDir, 0700)
	configFilePath := filepath.Join(configFileDir, ConfigFile)
	file, err := os.Open(configFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, &configLoadError{operation: "open", path: configFilePath, err: err}
	}
	defer file.Close()
	_ = file.Chmod(0600)

	fileContent, err := ioutil.ReadAll(file)
	if err != nil {
		return nil, &configLoadError{operation: "read", path: configFilePath, err: err}
	}
	if len(bytes.TrimSpace(fileContent)) == 0 {
		return nil, nil
	}

	cfg := &Configure{}
	err = json.Unmarshal(fileContent, cfg)
	if err != nil {
		return nil, &configLoadError{operation: "parse", path: configFilePath, err: err}
	}

	return cfg, nil
}

// runtimeConfig returns the in-memory config used by the current CLI process.
func runtimeConfig() *Configure {
	if ctx != nil && ctx.config != nil {
		return ctx.config
	}
	return config
}

// setRuntimeConfig keeps the global config references in sync after updates.
func setRuntimeConfig(cfg *Configure) {
	if ctx != nil {
		ctx.config = cfg
	}
	config = cfg
}

// setEnableColor persists the color preference, initializing the config when
// no config file exists yet (e.g. a fresh install).
func setEnableColor(enabled bool) error {
	cfg := runtimeConfig()
	if cfg == nil {
		var err error
		cfg, err = loadConfig()
		if err != nil {
			return err
		}
		if cfg == nil {
			cfg = &Configure{Profiles: make(map[string]*Profile)}
		}
	}
	cfg.EnableColor = enabled
	if err := WriteConfigToFile(cfg); err != nil {
		return err
	}
	setRuntimeConfig(cfg)
	return nil
}

// WriteConfigToFile store config
func WriteConfigToFile(config *Configure) error {
	configFileMu.Lock()
	defer configFileMu.Unlock()

	configFileDir, err := configFileDirFunc()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(configFileDir, 0700); err != nil {
		return err
	}
	_ = os.Chmod(configFileDir, 0700)

	targetPath := filepath.Join(configFileDir, ConfigFile)
	if err := ensureConfigReplaceable(targetPath); err != nil {
		return err
	}

	dir := filepath.Dir(targetPath)
	tempFile, err := os.CreateTemp(dir, ".tmp-config-*")
	if err != nil {
		return err
	}
	tempName := tempFile.Name()
	defer func() {
		_ = tempFile.Close()
		_ = os.Remove(tempName)
	}()
	_ = tempFile.Chmod(0600)

	data, err := marshalConfig(config)
	if err != nil {
		return err
	}
	if _, err := tempFile.Write(data); err != nil {
		return err
	}
	// Flush before the rename so a crash cannot leave an empty config behind.
	if err := tempFile.Sync(); err != nil {
		return err
	}
	if err := tempFile.Close(); err != nil {
		return err
	}

	// os.Rename replaces the target atomically (also on Windows). Never delete
	// the existing config to retry: a second failure would lose it.
	if err := os.Rename(tempName, targetPath); err != nil {
		return err
	}
	_ = os.Chmod(targetPath, 0600)
	return nil
}

// ensureConfigReplaceable refuses to replace a config file that exists but
// cannot be read or parsed. Such a file was never loaded, so the config being
// written does not contain its profiles and replacing it would lose them.
func ensureConfigReplaceable(path string) error {
	data, err := ioutil.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("refusing to overwrite: %w; fix or remove the file", &configLoadError{operation: "read", path: path, err: err})
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, &Configure{}); err != nil {
		return fmt.Errorf("refusing to overwrite: %w; fix or remove the file", &configLoadError{operation: "parse", path: path, err: err})
	}
	return nil
}

// warnConfigLoadError reports a config file that exists but could not be used,
// so later "no profile" or "credentials not configured" messages are not
// mistaken for a missing configuration.
func warnConfigLoadError(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v; continuing without it. Fix or remove the file.\n", err)
	}
}

func marshalConfig(config *Configure) ([]byte, error) {
	data, err := json.MarshalIndent(config, "", "    ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func (config *Configure) SetRandomCurrentProfile() {
	if config == nil {
		return
	}

	if config.Profiles == nil || len(config.Profiles) == 0 {
		config.Current = ""
		return
	}

	config.Current = ""
	for key := range config.Profiles {
		if config.Current == "" {
			config.Current = key
			break
		}
	}
}

func setConfigProfile(profile *Profile) error {
	var (
		exist          bool
		currentProfile *Profile
		cfg            *Configure
	)

	// if config not exist, create an empty config
	if cfg = ctx.config; cfg == nil {
		cfg = &Configure{
			Profiles: make(map[string]*Profile),
		}
	}
	if cfg.Profiles == nil {
		cfg.Profiles = make(map[string]*Profile)
	}

	// check if the target profileFlags already exists
	// otherwise create a new profileFlags
	if currentProfile, exist = cfg.Profiles[profile.Name]; !exist {
		currentProfile = &Profile{
			Name:         profile.Name,
			Mode:         ModeAK,
			DisableSSL:   new(bool),
			UseDualStack: new(bool),
		}
		*currentProfile.DisableSSL = false
		*currentProfile.UseDualStack = false
	}

	nextProfile := mergeProfile(currentProfile, profile)
	if err := validateProfileMode(nextProfile); err != nil {
		return err
	}

	cfg.Profiles[nextProfile.Name] = nextProfile
	cfg.Current = nextProfile.Name
	// 写入配置文件，完成持久化。
	return WriteConfigToFile(cfg)
}

// mergeProfile 只合并用户显式传入的字段，避免局部更新 profile 时清空旧凭证或开关。
func mergeProfile(base *Profile, input *Profile) *Profile {
	merged := cloneProfile(base)
	if merged == nil {
		merged = &Profile{}
	}
	if input == nil {
		return merged
	}

	if input.Name != "" {
		merged.Name = input.Name
	}
	if input.AccessKey != "" {
		merged.AccessKey = input.AccessKey
	}
	if input.SecretKey != "" {
		merged.SecretKey = input.SecretKey
	}
	if input.Region != "" {
		merged.Region = input.Region
	}
	if input.Endpoint != "" {
		merged.Endpoint = input.Endpoint
	}
	if input.EndpointResolver != "" {
		merged.EndpointResolver = input.EndpointResolver
	}
	if input.HTTPProxy != "" {
		merged.HTTPProxy = input.HTTPProxy
	}
	if input.HTTPSProxy != "" {
		merged.HTTPSProxy = input.HTTPSProxy
	}
	if input.SessionToken != "" {
		merged.SessionToken = input.SessionToken
	}
	if input.DisableSSL != nil {
		if merged.DisableSSL == nil {
			merged.DisableSSL = new(bool)
		}
		*merged.DisableSSL = *input.DisableSSL
	}
	if input.UseDualStack != nil {
		if merged.UseDualStack == nil {
			merged.UseDualStack = new(bool)
		}
		*merged.UseDualStack = *input.UseDualStack
	}
	if input.SsoSessionName != "" {
		merged.SsoSessionName = input.SsoSessionName
	}
	if input.AccountId != "" {
		merged.AccountId = input.AccountId
	}
	if input.RoleName != "" {
		merged.RoleName = input.RoleName
	}
	if input.OidcTokenFile != "" {
		merged.OidcTokenFile = input.OidcTokenFile
	}
	if input.RoleTrn != "" {
		merged.RoleTrn = input.RoleTrn
	}
	if input.Mode != "" {
		merged.Mode = input.Mode
	}
	// 仅新建 profile 时默认 mode 为 ak，修改已有 profile 时保留原 mode
	if base == nil && merged.Mode == "" {
		merged.Mode = ModeAK
	}

	return merged
}

// cloneProfile 深拷贝含指针的 profile 字段，避免 merge 时意外修改调用方对象。
func cloneProfile(profile *Profile) *Profile {
	if profile == nil {
		return nil
	}
	clone := *profile
	if profile.DisableSSL != nil {
		clone.DisableSSL = new(bool)
		*clone.DisableSSL = *profile.DisableSSL
	}
	if profile.UseDualStack != nil {
		clone.UseDualStack = new(bool)
		*clone.UseDualStack = *profile.UseDualStack
	}
	return &clone
}

func getConfigProfile(profileName string, showSensitive bool) error {
	var (
		exist          bool
		currentProfile *Profile
		cfg            *Configure
	)

	// if config not exist, return
	if cfg = ctx.config; cfg == nil {
		fmt.Println("no profile created")
		return nil
	}

	if profileName == "" {
		fmt.Printf("no profile name specified, show current profile: [%v]\n", cfg.Current)
		profileName = cfg.Current
	}

	// check if the target profile already exists, otherwise print an empty profileFlags
	if currentProfile, exist = cfg.Profiles[profileName]; !exist || currentProfile == nil {
		currentProfile = &Profile{}
	}

	util.ShowJson(currentProfile.ToDisplayMap(showSensitive), cfg.EnableColor)
	return nil
}

func listConfigProfiles(showSensitive bool) error {
	var (
		cfg *Configure
	)

	// if config not exist, return
	if cfg = ctx.config; cfg == nil {
		fmt.Println("no profile created")
		return nil
	}

	fmt.Printf("*** current profile: %v ***\n", ctx.config.Current)
	for _, profile := range ctx.config.Profiles {
		util.ShowJson(profile.ToDisplayMap(showSensitive), cfg.EnableColor)
	}
	return nil
}

func deleteConfigProfile(profileName string) error {
	var (
		exist bool
		cfg   *Configure
	)

	// if config not exist, return error
	if cfg = ctx.config; cfg == nil {
		return fmt.Errorf("configuration profile %v not found", profileName)
	}

	// check if the target profileFlags exists
	if _, exist = cfg.Profiles[profileName]; !exist {
		return fmt.Errorf("configuration profile %v not found", profileName)
	}

	// delete profileFlags and write change to config file
	delete(cfg.Profiles, profileName)
	if profileName == cfg.Current {
		cfg.SetRandomCurrentProfile()
		fmt.Printf("delete current profile, set new current profile to [%v]\n", cfg.Current)
	}

	// 写入配置文件，完成持久化。
	return WriteConfigToFile(cfg)
}

func changeConfigProfile(profileName string) error {
	var (
		exist bool
		cfg   *Configure
	)

	// if config not exist, return error
	if cfg = ctx.config; cfg == nil {
		return fmt.Errorf("configuration profile %v not found", profileName)
	}

	// check if the target profileFlags exists
	if _, exist = cfg.Profiles[profileName]; !exist {
		return fmt.Errorf("configuration profile %v not found", profileName)
	}

	// if not change,skip it
	if profileName == cfg.Current {
		return nil
	}

	// change current
	cfg.Current = profileName
	// 写入配置文件，完成持久化。
	return WriteConfigToFile(cfg)
}

func (p *Profile) ToMap() map[string]interface{} {
	data, _ := json.Marshal(p)
	m := make(map[string]interface{})
	json.Unmarshal(data, &m)

	return m
}

// ToDisplayMap returns the profile as a map for display.
// Unless showSensitive is true, the fields listed in profileMaskRules are masked.
// Only the returned copy is changed; the profile itself is left untouched.
func (p *Profile) ToDisplayMap(showSensitive bool) map[string]interface{} {
	m := p.ToMap()
	if showSensitive {
		return m
	}

	for _, rule := range profileMaskRules {
		if value, ok := m[rule.Field].(string); ok && value != "" {
			m[rule.Field] = maskConfigValue(value, rule.KeepLast)
		}
	}
	return m
}

// maskConfigValue masks value according to keepLast.
//   - keepLast <= 0: the whole value is masked and maskedConfigValue is returned.
//   - keepLast > 0: a fixed number of asterisks followed by the last keepLast
//     characters is returned.
//
// If the value is no longer than 2*keepLast, showing its tail would expose most
// of it, so it falls back to a full mask. The value is cut by rune so multibyte
// characters are never split. An empty value is returned as is.
func maskConfigValue(value string, keepLast int) string {
	if value == "" {
		return ""
	}
	runes := []rune(value)
	if keepLast <= 0 || len(runes) <= keepLast*2 {
		return maskedConfigValue
	}
	return strings.Repeat("*", maskedConfigPadding) + string(runes[len(runes)-keepLast:])
}

func (p *Profile) String() string {
	b, _ := json.MarshalIndent(p, "", "    ")
	return string(b)
}

// setSsoSession 保存/更新 SSO 会话配置。
// 该函数会规范化 scopes，初始化配置结构，并将会话写入配置文件。
func setSsoSession(session *SsoSession) error {
	var (
		cfg *Configure
	)
	scopes, err := normalizeRegistrationScopes(session.RegistrationScopes)
	if err != nil {
		return err
	}

	// 若配置为空则初始化基础结构。
	if cfg = ctx.config; cfg == nil {
		cfg = &Configure{
			Profiles:   make(map[string]*Profile),
			SsoSession: make(map[string]*SsoSession),
		}
	}

	// 确保 SsoSession 映射已初始化。
	if cfg.SsoSession == nil {
		cfg.SsoSession = make(map[string]*SsoSession)
	}

	// 构建新会话对象，使用规范化后的 scopes。
	newSession := &SsoSession{
		Name:               session.Name,
		StartURL:           session.StartURL,
		Region:             session.Region,
		RegistrationScopes: scopes,
	}

	// 写入内存配置并提示成功。
	cfg.SsoSession[session.Name] = newSession

	// 写入配置文件，完成持久化。
	return WriteConfigToFile(cfg)
}
