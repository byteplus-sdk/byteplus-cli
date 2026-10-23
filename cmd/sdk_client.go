package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/byteplusquery"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/client"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/client/metadata"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/credentials"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/custom"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/defaults"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/endpoints"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/request"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/session"
	"github.com/byteplus-sdk/byteplus-go-sdk-v2/byteplus/signer/byteplussign"
)

type SdkClient struct {
	Config      *byteplus.Config
	Session     *session.Session
	DebugLogger *DebugLogger
}

type SdkClientInfo struct {
	ServiceName string
	Action      string
	Version     string
	Method      string
	ContentType string
	// Headers are custom HTTP headers from --header Name=Value. Content-Type is
	// also carried in ContentType so protocol selection can happen before build.
	Headers []requestHeader
}

// selectInvocationProfile 解析本次调用使用的 profile，选择规则由 SDK
// defaults.SelectCliProfile 统一实现（与 NewSimpleClient 的凭证选择同源）：
// ---profile > config.Current > 环境变量（BYTEPLUS_PROFILE / BYTEPLUS_CLI_PROFILE）。
// 注意：
//   - Current / env 指向的 profile 不存在时不报错，profile 为 nil，走默认凭证链；
//   - ---profile 指定了不存在的名字时返回 error；
//   - c.config 为 nil（配置未能加载）时忽略 profile 相关 flag（与历史行为一致）。
//
// 返回值 name/source 供 debug 日志使用；profile 为 nil 表示未选中有效 profile。
func selectInvocationProfile(c *Context) (name, source string, profile *Profile, err error) {
	if c == nil || c.config == nil {
		return "", defaults.CredentialSourceDefaultChain, nil, nil
	}
	sel, err := defaults.SelectCliProfile(cliOrDefaultOptions(c))
	if err != nil {
		return explicitProfileFlag(c), "flag", nil, err
	}
	name, source, profile = selectedCliProfile(c, sel)
	return name, source, profile, nil
}

// cliOrDefaultOptions 构造 SDK 凭证选择参数：与历史行为一致，profile 从 bp 自己的
// config.json（configFileDirFunc，不读 BYTEPLUS_CLI_CONFIG_FILE）中选择，CliProvider
// 的配置路径留空由 SDK 自行解析（BYTEPLUS_CLI_CONFIG_FILE / ~/.byteplus/config.json）。
// 仅在配置已加载时传入 ---profile；调用方需在 c.config 为 nil 时跳过 profile 选择。
func cliOrDefaultOptions(c *Context) defaults.CliOrDefaultOptions {
	opts := defaults.CliOrDefaultOptions{Persist: true}
	if dir, err := configFileDirFunc(); err == nil {
		opts.SelectionConfigPath = filepath.Join(dir, ConfigFile)
	}
	if c != nil && c.config != nil {
		opts.Profile = explicitProfileFlag(c)
	}
	return opts
}

// explicitProfileFlag 读取 ---profile（去空白）。
func explicitProfileFlag(c *Context) string {
	if c == nil || c.fixedFlags == nil {
		return ""
	}
	if f := c.fixedFlags.GetByName("profile"); f != nil {
		return strings.TrimSpace(f.GetValue())
	}
	return ""
}

// selectedCliProfile 把 SDK 的选择结果映射为 bp 的 profile 与 debug 日志字段。
// SDK 从磁盘读取配置；内存中的配置缺少该 profile 时（例如配置在运行期间被修改），
// 使用空 profile，region 等配置回落到环境变量与 flag。
func selectedCliProfile(c *Context, sel *defaults.CredentialSelection) (name, source string, profile *Profile) {
	if sel == nil || sel.DefaultChain {
		return "", defaults.CredentialSourceDefaultChain, nil
	}
	source = sel.Source
	if source == defaults.CredentialSourceExplicit {
		source = "flag"
	}
	if c != nil && c.config != nil {
		profile = c.config.Profiles[sel.ProfileName]
	}
	if profile == nil {
		profile = &Profile{Name: sel.ProfileName}
	}
	return sel.ProfileName, source, profile
}

// validateProfileIfSpecified 在指定了 ---profile 时校验该 profile 是否存在。
// 规则与 NewSimpleClient 一致；force 预检在创建 client 之前调用，以便尽早给出明确错误。
func validateProfileIfSpecified(c *Context) error {
	_, _, _, err := selectInvocationProfile(c)
	return err
}

// explicitEndpointFlag 读取 ---endpoint：去空白后非空则返回，否则返回 ""（表示未设置）。
func explicitEndpointFlag(c *Context) string {
	if c == nil || c.fixedFlags == nil {
		return ""
	}
	f := c.fixedFlags.GetByName("endpoint")
	if f == nil {
		return ""
	}
	return strings.TrimSpace(f.GetValue())
}

// isAutoAddressingEndpoint 判断 endpoint 是否为 auto-addressing 特殊值（大小写不敏感）。
// 该值表示走 SDK standard resolver，而不是固定 host。
func isAutoAddressingEndpoint(s string) bool {
	return strings.ToLower(strings.TrimSpace(s)) == "auto-addressing"
}

// endpointSourcesFromProfileAndEnv 读取 ---endpoint 覆盖之前的 host/resolver 来源。
// 有 profile 时：profile 字段优先，字段为空再回落 BYTEPLUS_ENDPOINT / BYTEPLUS_ENDPOINT_RESOLVER；
// 无 profile 时：直接读环境变量。
func endpointSourcesFromProfileAndEnv(profile *Profile) (endpoint, resolver string) {
	if profile != nil {
		endpoint = strings.TrimSpace(profile.Endpoint)
		if endpoint == "" {
			endpoint = strings.TrimSpace(os.Getenv("BYTEPLUS_ENDPOINT"))
		}
		resolver = strings.TrimSpace(profile.EndpointResolver)
		if resolver == "" {
			resolver = strings.TrimSpace(os.Getenv("BYTEPLUS_ENDPOINT_RESOLVER"))
		}
		return endpoint, resolver
	}
	return strings.TrimSpace(os.Getenv("BYTEPLUS_ENDPOINT")),
		strings.TrimSpace(os.Getenv("BYTEPLUS_ENDPOINT_RESOLVER"))
}

// resolveClientEndpoint 按 NewSimpleClient 完整优先级解析最终 host/resolver：
//
//	显式 ---endpoint（非空时清空 resolver）
//	> profile/env 的 resolver + host
//	> （由调用方再交给 classifyEndpoint / SDK 默认解析）
func resolveClientEndpoint(c *Context, profile *Profile) (endpoint, resolver string) {
	endpoint, resolver = endpointSourcesFromProfileAndEnv(profile)
	if ep := explicitEndpointFlag(c); ep != "" {
		return ep, ""
	}
	return endpoint, resolver
}

// endpointMode 表示 resolveClientEndpoint 结果在 SDK 上的落地方式。
// NewSimpleClient 应用配置与 force 未收录 service 的固定 host 预检共用此分类。
type endpointMode int

const (
	// endpointModeSDKDefault：无固定 host、无 standard resolver，交给 SDK 按 service+region 解析。
	endpointModeSDKDefault endpointMode = iota
	// endpointModeStandardResolver：使用 standard endpoint resolver（含 auto-addressing）。
	endpointModeStandardResolver
	// endpointModeFixedHost：使用显式固定 host（WithEndpoint）。
	endpointModeFixedHost
)

// classifyEndpoint 解释 resolveClientEndpoint 得到的 host+resolver，输出唯一落地模式。
// 规则：
//   - resolver=standard → standard（忽略 host）；
//   - host 为空 → SDK 默认；
//   - host 为 auto-addressing → standard；
//   - 其它非空 host → 固定 host。
//
// 必须同时被 NewSimpleClient 与 hasEffectiveFixedEndpoint 使用，避免双源漂移。
func classifyEndpoint(endpoint, resolver string) endpointMode {
	if strings.ToLower(strings.TrimSpace(resolver)) == "standard" {
		return endpointModeStandardResolver
	}
	if strings.TrimSpace(endpoint) == "" {
		return endpointModeSDKDefault
	}
	if isAutoAddressingEndpoint(endpoint) {
		return endpointModeStandardResolver
	}
	return endpointModeFixedHost
}

// hasEffectiveFixedEndpoint 判断按 NewSimpleClient 规则最终是否会落到固定 host。
// 供 force 未收录 service 预检使用；内部依赖 classifyEndpoint，不得再写第二套判断。
// 若 profile 选择报错则返回 false（validateForceCall 会先校验 profile 并返回明确错误）。
func hasEffectiveFixedEndpoint(c *Context) bool {
	_, _, profile, err := selectInvocationProfile(c)
	if err != nil {
		// validateForceCall 会先校验 profile；其它调用方视为“无固定 host”。
		return false
	}
	endpoint, resolver := resolveClientEndpoint(c, profile)
	return classifyEndpoint(endpoint, resolver) == endpointModeFixedHost
}

// NewSimpleClient creates an SDK client. Credentials and profile selection come from the SDK
// (defaults.NewCliOrDefaultCredentials, same rules as selectInvocationProfile):
//  1. A selected profile is resolved by the SDK CliProvider for that profile. SSO / console-login
//     credentials are retrieved eagerly; expired tokens are refreshed and written back to the
//     shared token cache, and a failed write-back is only reported as a warning.
//  2. Without a profile the SDK default credential chain (Env → OIDC → CliProvider → EcsRole) is
//     used, unless BYTEPLUS_DISABLE_DEFAULT_CREDENTIALS=true.
//
// Region / endpoint / proxy / SSL / dual-stack settings remain CLI concerns.
func NewSimpleClient(ctx *Context) (*SdkClient, error) {
	var (
		region, endpoint string
		endpointResolver string
		httpProxy        string
		httpsProxy       string
		disableSSl       bool
		useDualStack     bool
	)
	if ctx == nil || ctx.fixedFlags == nil {
		return nil, fmt.Errorf("invalid context for creating sdk client")
	}

	// 凭证与 profile 选择统一由 SDK 完成（与 selectInvocationProfile 同源）。选中 profile 时
	// 使用持久化 CliProvider：SSO / Console Login 过期时续期并按共享 cache 协议写回 token
	// cache，供 bp 与其他使用 SDK 的 CLI 复用；同一 provider 也负责长进程后续的续期。
	var (
		creds *credentials.Credentials
		sel   *defaults.CredentialSelection
		err   error
	)
	if ctx.config == nil {
		// 配置未能加载：与历史行为一致，不选择 profile（忽略 ---profile / current / env）。
		if os.Getenv("BYTEPLUS_DISABLE_DEFAULT_CREDENTIALS") == "true" {
			return nil, fmt.Errorf("no profile configured and default credential chain is disabled (BYTEPLUS_DISABLE_DEFAULT_CREDENTIALS=true)")
		}
		creds = defaults.NewDefaultCredentialProvider()
		sel = &defaults.CredentialSelection{Source: defaults.CredentialSourceDefaultChain, DefaultChain: true}
	} else if creds, sel, err = defaults.NewCliOrDefaultCredentials(cliOrDefaultOptions(ctx)); err != nil {
		return nil, err
	}
	profileName, profileSource, currentProfile := selectedCliProfile(ctx, sel)

	if currentProfile != nil {
		switch strings.ToLower(strings.TrimSpace(currentProfile.Mode)) {
		case ModeConsoleLogin, ModeSSO:
			// 提前获取凭证：过期时由 SDK 续期并写回 token cache，失败时尽早给出可读错误。
			if _, err := creds.Get(); err != nil {
				if strings.EqualFold(strings.TrimSpace(currentProfile.Mode), ModeConsoleLogin) {
					return nil, fmt.Errorf("failed to refresh session token. Please run 'bp login' to re-authenticate. %w", err)
				}
				return nil, err
			}
			if strings.EqualFold(strings.TrimSpace(currentProfile.Mode), ModeSSO) {
				warnSsoCachePersistError(sel.CliProvider.LastPersistError())
			} else {
				warnLoginCachePersistError(sel.CliProvider.LastPersistError())
			}
		}

		region = currentProfile.Region
		if region == "" {
			region = os.Getenv("BYTEPLUS_REGION")
		}
		httpProxy = currentProfile.HTTPProxy
		httpsProxy = currentProfile.HTTPSProxy
		if currentProfile.DisableSSL != nil {
			disableSSl = *currentProfile.DisableSSL
		}
		if currentProfile.UseDualStack != nil {
			useDualStack = *currentProfile.UseDualStack
		}
	} else {
		region = os.Getenv("BYTEPLUS_REGION")
		ssl := os.Getenv("BYTEPLUS_DISABLE_SSL")
		if ssl == "true" || ssl == "false" {
			disableSSl, _ = strconv.ParseBool(ssl)
		}
		dualStack := os.Getenv("BYTEPLUS_USE_DUALSTACK")
		if dualStack == "true" || dualStack == "false" {
			useDualStack, _ = strconv.ParseBool(dualStack)
		}
	}

	// --region 运行时覆盖 region
	if f := ctx.fixedFlags.GetByName("region"); f != nil && f.GetValue() != "" {
		region = f.GetValue()
	}

	// endpoint 优先级：--endpoint / ---endpoint（清空 resolver）> profile/env resolver/host > SDK 默认
	endpoint, endpointResolver = resolveClientEndpoint(ctx, currentProfile)
	mode := classifyEndpoint(endpoint, endpointResolver)

	if region == "" {
		if currentProfile == nil && !hasLocalCredentialSignal() {
			return nil, fmt.Errorf("credentials not configured, please run 'bp login' or 'bp configure set', or set BYTEPLUS_ACCESS_KEY and BYTEPLUS_SECRET_KEY environment variables")
		}
		return nil, fmt.Errorf("region not set, please set it via profile, --region flag, or BYTEPLUS_REGION environment variable")
	}

	config := byteplus.NewConfig().
		WithRegion(region).
		WithCredentials(creds).
		WithDisableSSL(disableSSl).
		WithForceJsonNumberDecode(func(context.Context, custom.RequestInfo) bool {
			return true
		})

	// endpoint 应用规则与 classifyEndpoint / hasEffectiveFixedEndpoint 共用同一解释。
	switch mode {
	case endpointModeStandardResolver:
		config.WithEndpointResolver(endpoints.NewStandardEndpointResolver())
	case endpointModeFixedHost:
		config.WithEndpoint(endpoint)
	}

	if useDualStack {
		config.WithUseDualStack(true)
	}
	if httpProxy != "" {
		config.WithHTTPProxy(httpProxy)
	}
	if httpsProxy != "" {
		config.WithHTTPSProxy(httpsProxy)
	}

	debugEndpoint := endpoint
	if mode == endpointModeStandardResolver {
		debugEndpoint = "standard-resolver"
	}
	debugLogClientConfig(ctx, debugClientConfig{
		ProfileName:          profileName,
		ProfileSource:        profileSource,
		CredentialMode:       debugCredentialMode(currentProfile),
		Region:               region,
		Endpoint:             debugEndpoint,
		EndpointResolver:     endpointResolver,
		DisableSSL:           disableSSl,
		UseDualStack:         useDualStack,
		HTTPProxyConfigured:  httpProxy != "",
		HTTPSProxyConfigured: httpsProxy != "",
	})

	sess, _ := session.NewSession(config)

	return &SdkClient{
		Config:      config,
		Session:     sess,
		DebugLogger: debugLoggerFromContext(ctx),
	}, nil
}

func hasLocalCredentialSignal() bool {
	if os.Getenv("BYTEPLUS_ACCESS_KEY") != "" || os.Getenv("BYTEPLUS_ACCESS_KEY_ID") != "" {
		return true
	}
	if os.Getenv("BYTEPLUS_OIDC_TOKEN_FILE") != "" || os.Getenv("BYTEPLUS_OIDC_ROLE_TRN") != "" {
		return true
	}
	if os.Getenv("BYTEPLUS_PROFILE") != "" || os.Getenv("BYTEPLUS_CLI_PROFILE") != "" {
		return true
	}
	if os.Getenv("BYTEPLUS_ECS_METADATA") != "" {
		return true
	}
	if os.Getenv("BYTEPLUS_CONTAINER_CREDENTIALS_FULL_URI") != "" {
		return true
	}
	return false
}

type debugClientConfig struct {
	ProfileName          string
	ProfileSource        string
	CredentialMode       string
	Region               string
	Endpoint             string
	EndpointResolver     string
	DisableSSL           bool
	UseDualStack         bool
	HTTPProxyConfigured  bool
	HTTPSProxyConfigured bool
}

func debugCredentialMode(profile *Profile) string {
	if profile == nil {
		return "default-chain"
	}
	mode := strings.ToLower(strings.TrimSpace(profile.Mode))
	if mode == "" {
		return ModeAK
	}
	return mode
}

func debugLogClientConfig(ctx *Context, info debugClientConfig) {
	logger := debugLoggerFromContext(ctx)
	if logger == nil || !logger.Enabled() {
		return
	}
	logger.Printf("client_config profile_source=%s profile=%s credential_mode=%s region=%s endpoint=%s endpoint_resolver=%s disable_ssl=%t use_dual_stack=%t http_proxy_configured=%t https_proxy_configured=%t",
		info.ProfileSource,
		info.ProfileName,
		info.CredentialMode,
		info.Region,
		info.Endpoint,
		info.EndpointResolver,
		info.DisableSSL,
		info.UseDualStack,
		info.HTTPProxyConfigured,
		info.HTTPSProxyConfigured,
	)
}

// clientConfigWithErrorProvider 对应新版 SDK Session.ClientConfigWithError。
type clientConfigWithErrorProvider interface {
	ClientConfigWithError(serviceName string, cfgs ...*byteplus.Config) (client.Config, error)
}

func (s *SdkClient) initClient(svc string, version string) (*client.Client, error) {
	if s == nil || s.Session == nil {
		return nil, fmt.Errorf("failed to initialize SDK client for service %q: session is not configured", svc)
	}
	// 较新的 SDK 提供 ClientConfigWithError：ClientConfig 解析失败时返回非空骨架配置，
	// 错误延迟到请求 Validate 阶段才暴露。优先使用前者，在构造阶段就返回可读错误。
	// 通过接口断言调用，兼容尚未提供该方法的旧版 SDK。
	var config client.Config
	if withErr, ok := interface{}(s.Session).(clientConfigWithErrorProvider); ok {
		var err error
		if config, err = withErr.ClientConfigWithError(svc); err != nil {
			return nil, fmt.Errorf("failed to initialize SDK client for service %q: %w", svc, err)
		}
	} else {
		config = s.Session.ClientConfig(svc)
	}
	// 旧版 SDK 的 ClientConfig 会吞掉 endpoint resolver 错误并返回零值配置。
	// 调用方可能传入 SDK 尚未收录的 service，必须在解引用前转成可读错误，避免 CLI panic。
	if config.Config == nil {
		return nil, fmt.Errorf("failed to initialize SDK client for service %q: endpoint or service configuration could not be resolved", svc)
	}
	c := client.New(
		*config.Config,
		metadata.ClientInfo{
			ServiceName:   svc,
			ServiceID:     svc,
			SigningName:   config.SigningName,
			SigningRegion: config.SigningRegion,
			Endpoint:      config.Endpoint,
			APIVersion:    version,
		},
		config.Handlers,
	)

	c.Handlers.Build.PushBackNamed(clientVersionAndUserAgentHandler)
	c.Handlers.Sign.PushBackNamed(byteplussign.SignRequestHandler)
	c.Handlers.Build.PushBackNamed(byteplusquery.BuildHandler)
	c.Handlers.Unmarshal.PushBackNamed(byteplusquery.UnmarshalHandler)
	c.Handlers.UnmarshalMeta.PushBackNamed(byteplusquery.UnmarshalMetaHandler)
	c.Handlers.UnmarshalError.PushBackNamed(byteplusquery.UnmarshalErrorHandler)
	s.addDebugRequestAttemptHandler(c)

	return c, nil
}

func (s *SdkClient) CallSdk(info SdkClientInfo, input interface{}) (output *map[string]interface{}, err error) {
	c, err := s.initClient(info.ServiceName, info.Version)
	if err != nil {
		return nil, err
	}
	op := &request.Operation{
		Name:       info.Action,
		HTTPMethod: strings.ToUpper(info.Method),
		HTTPPath:   "/",
	}
	if input == nil {
		input = &map[string]interface{}{}
	}
	output = &map[string]interface{}{}
	req := c.NewRequest(op, input, output)
	applySdkRequestHeaders(req, info)
	// The SDK query build handler canonicalizes JSON Content-Type while encoding
	// the body. Restore the user's exact value after body construction and before
	// SigV4 signing so the signed and transmitted headers are identical.
	req.Handlers.Build.PushBackNamed(request.NamedHandler{
		Name: "byteplus-cli.apply-request-headers",
		Fn: func(built *request.Request) {
			applySdkRequestHeaders(built, info)
		},
	})
	err = req.Send()
	return output, err
}

func applySdkRequestHeaders(req *request.Request, info SdkClientInfo) {
	if req == nil || req.HTTPRequest == nil {
		return
	}
	if strings.TrimSpace(info.ContentType) != "" {
		req.HTTPRequest.Header.Set("Content-Type", info.ContentType)
	}
	for _, h := range info.Headers {
		req.HTTPRequest.Header.Set(h.Name, h.Value)
	}
}
