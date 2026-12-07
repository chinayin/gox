package alikms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	kms20160120 "github.com/alibabacloud-go/kms-20160120/v3/client"
	"github.com/alibabacloud-go/tea/tea"
	"github.com/aliyun/alibabacloud-secretsmanager-client-go-v2/sdk/models"
	"github.com/aliyun/alibabacloud-secretsmanager-client-go-v2/sdk/service"
	"github.com/chinayin/gox/config"
	"golang.org/x/sync/singleflight"
)

const (
	schemeKMS          = "kms"
	defaultStage       = "ACSCurrent"
	defaultEnvRegion   = "CONFIG_KMS_REGION"
	defaultEnvEndpoint = "CONFIG_KMS_ENDPOINT"
	defaultEnvCAFile   = "CONFIG_KMS_CA_FILE"
	defaultEnvKeyFile  = "CONFIG_KMS_CLIENT_KEY_FILE"
	defaultEnvPassFile = "CONFIG_KMS_CLIENT_KEY_PASSWORD_FILE" //nolint:gosec // 环境变量名常量，非凭据本身
	defaultEnvPass     = "CONFIG_KMS_CLIENT_KEY_PASSWORD"      //nolint:gosec // 环境变量名常量，非凭据本身
	defaultEnvPrefix   = "CONFIG_KMS_PREFIX"
)

// Config 定义阿里云 KMS 3.0 凭据管家（AAP ClientKey）连接配置。
// 支持在业务本地配置文件/Go 代码中显式传入，也支持通过 CONFIG_KMS_* 环境变量自动构造。
type Config struct {
	RegionID              string `mapstructure:"region_id"`                // 阿里云区域（如 "cn-hangzhou"）
	Endpoint              string `mapstructure:"endpoint"`                 // KMS 实例内网网关（如 "<instanceId>.cryptoservice.kms.aliyuncs.com"）
	CAFile                string `mapstructure:"ca_file"`                  // 可选：KMS 实例 CA 证书文件路径
	ClientKeyFile         string `mapstructure:"client_key_file"`          // AAP ClientKey JSON 配置文件路径（必填）
	ClientKeyPasswordFile string `mapstructure:"client_key_password_file"` // ClientKey 密码文件路径（与 ClientKeyPassword 二选一）
	ClientKeyPassword     string `mapstructure:"client_key_password"`      // 可选：直接传入 ClientKey 密码字符串（自动落 0600 临时文件，Close 时清理）
	Prefix                string `mapstructure:"prefix"`                   // 可选凭据名前缀（如 "dev"/"uat"/"prod"/"aws-us-dev"/"aws-sg-prod"），留空原样查找
}

// secretClient 抽象官方 service.SecretManagerClient 的最小能力，便于离线单元测试。
type secretClient interface {
	GetSecretValue(req *kms20160120.GetSecretValueRequest) (*kms20160120.GetSecretValueResponse, error)
	Close() error
}

type secretClientBuilder func(cfg Config) (secretClient, func(), error)

// Resolver 基于阿里云官方 alibabacloud-secretsmanager-client-go-v2 实现 config.ScopedResolver。
// 实例本身长期复用单一底层 KMS 客户端；每次 LoadContext/Render 调用 NewScope() 创建临时去重作用域。
type Resolver struct {
	cfg     Config
	prefix  string
	builder secretClientBuilder

	mu      sync.Mutex
	client  secretClient
	cleanup func()
	closed  bool
}

var (
	_ config.Resolver       = (*Resolver)(nil)
	_ config.ScopedResolver = (*Resolver)(nil)
	_ io.Closer             = (*Resolver)(nil)
)

func init() {
	config.RegisterResolverFactory(schemeKMS, func(_ context.Context) (config.Resolver, error) {
		return newResolverFromEnvIfConfigured()
	})
}

// NewResolver 使用显式 Config 创建阿里云 KMS 解析器（默认 ClientKey 认证）。
func NewResolver(cfg Config) (*Resolver, error) {
	normalized, err := normalizeAndValidateConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &Resolver{
		cfg:     normalized,
		prefix:  normalizePrefix(normalized.Prefix),
		builder: defaultSecretClientBuilder,
	}, nil
}

// NewResolverFromEnv 从 CONFIG_KMS_* 环境变量读取配置并创建阿里云 KMS 解析器。
func NewResolverFromEnv() (*Resolver, error) {
	return NewResolver(configFromEnv())
}

func newResolverFromEnvIfConfigured() (config.Resolver, error) {
	cfg := configFromEnv()
	// 本地离线开发未配置 KMS 时返回 (nil, nil) 静默跳过，不阻塞非 KMS 服务启动
	if cfg.Endpoint == "" && cfg.ClientKeyFile == "" {
		return nil, nil //nolint:nilnil // ResolverFactory 契约约定返回 (nil, nil) 表示跳过装配
	}
	return NewResolver(cfg)
}

func configFromEnv() Config {
	return Config{
		RegionID:              strings.TrimSpace(os.Getenv(defaultEnvRegion)),
		Endpoint:              strings.TrimSpace(os.Getenv(defaultEnvEndpoint)),
		CAFile:                strings.TrimSpace(os.Getenv(defaultEnvCAFile)),
		ClientKeyFile:         strings.TrimSpace(os.Getenv(defaultEnvKeyFile)),
		ClientKeyPasswordFile: strings.TrimSpace(os.Getenv(defaultEnvPassFile)),
		ClientKeyPassword:     os.Getenv(defaultEnvPass),
		Prefix:                strings.TrimSpace(os.Getenv(defaultEnvPrefix)),
	}
}

// Scheme 返回协议名 "kms"，对应占位符 ${kms:<secret-name>[?version=<stage>][#<json-key>]}。
func (r *Resolver) Scheme() string {
	return schemeKMS
}

// Resolve 单次解析指定 KMS 凭据引用（如需在同一次加载中共享去重缓存，请由 config.Loader 自动调用 NewScope）。
func (r *Resolver) Resolve(ctx context.Context, target string) (string, error) {
	return r.NewScope().Resolve(ctx, target)
}

// NewScope 创建存活于单次配置加载周期的去重作用域：
// 指向同一 (secretName, versionStage) 的多个字段（如 DSN 中的 #AccountName 与 #AccountPassword）
// 仅发起 1 次 KMS RPC，加载结束即随作用域被回收，不残留陈旧缓存。
func (r *Resolver) NewScope() config.Resolver {
	return &scopedResolver{
		parent: r,
		cache:  make(map[secretCacheKey]string),
	}
}

// Close 幂等关闭底层 KMS 客户端并清理可能生成的临时密码文件。
func (r *Resolver) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	client := r.client
	cleanup := r.cleanup
	r.client = nil
	r.cleanup = nil
	r.mu.Unlock()

	var closeErr error
	if client != nil {
		closeErr = client.Close()
	}
	if cleanup != nil {
		cleanup()
	}
	return closeErr
}

func (r *Resolver) getOrCreateClient() (secretClient, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.closed {
		return nil, fmt.Errorf("gox/config/resolver/alikms: resolver already closed")
	}
	if r.client != nil {
		return r.client, nil
	}

	client, cleanup, err := r.builder(r.cfg)
	if err != nil {
		return nil, fmt.Errorf("gox/config/resolver/alikms: init client: %w", err)
	}
	r.client = client
	r.cleanup = cleanup
	return client, nil
}

func (r *Resolver) fetchSecret(ctx context.Context, secretName, versionStage string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	client, err := r.getOrCreateClient()
	if err != nil {
		return "", err
	}

	req := &kms20160120.GetSecretValueRequest{
		SecretName:   tea.String(secretName),
		VersionStage: tea.String(versionStage),
	}

	type rpcResult struct {
		resp *kms20160120.GetSecretValueResponse
		err  error
	}
	ch := make(chan rpcResult, 1)
	go func() {
		resp, callErr := client.GetSecretValue(req)
		ch <- rpcResult{resp: resp, err: callErr}
	}()

	select {
	case <-ctx.Done():
		return "", fmt.Errorf("gox/config/resolver/alikms: get secret %q: %w", secretName, ctx.Err())
	case res := <-ch:
		if res.err != nil {
			return "", sanitizeKMSError(secretName, res.err)
		}
		if res.resp == nil || res.resp.Body == nil || res.resp.Body.SecretData == nil {
			return "", fmt.Errorf("gox/config/resolver/alikms: empty secret data for %q", secretName)
		}
		return tea.StringValue(res.resp.Body.SecretData), nil
	}
}

type secretCacheKey struct {
	name  string
	stage string
}

type scopedResolver struct {
	parent *Resolver
	group  singleflight.Group
	mu     sync.RWMutex
	cache  map[secretCacheKey]string
}

func (s *scopedResolver) Scheme() string {
	return schemeKMS
}

func (s *scopedResolver) Resolve(ctx context.Context, target string) (string, error) {
	parsed, err := parseTarget(target, s.parent.prefix)
	if err != nil {
		return "", err
	}

	rawData, err := s.getOrFetch(ctx, parsed.secretName, parsed.versionStage)
	if err != nil {
		return "", err
	}

	if parsed.jsonKey == "" {
		return rawData, nil
	}
	return extractJSONScalar(rawData, parsed.jsonKey, parsed.secretName)
}

func (s *scopedResolver) getOrFetch(ctx context.Context, secretName, versionStage string) (string, error) {
	key := secretCacheKey{name: secretName, stage: versionStage}

	s.mu.RLock()
	if cached, ok := s.cache[key]; ok {
		s.mu.RUnlock()
		return cached, nil
	}
	s.mu.RUnlock()

	sfKey := secretName + "@" + versionStage
	val, err, _ := s.group.Do(sfKey, func() (any, error) {
		fetched, fetchErr := s.parent.fetchSecret(ctx, secretName, versionStage)
		if fetchErr != nil {
			return "", fetchErr
		}
		s.mu.Lock()
		s.cache[key] = fetched
		s.mu.Unlock()
		return fetched, nil
	})
	if err != nil {
		return "", err
	}
	str, _ := val.(string)
	return str, nil
}

type parsedTarget struct {
	secretName   string
	versionStage string
	jsonKey      string
}

// parseTarget 按 RFC 3986 顺序解析 <secret-name>[?version=<stage>][#<json-key>]。
// - 相对路径（不以 "/" 开头）自动拼接配置的 prefix（留空则原样查找）；
// - 绝对路径（以 "/" 开头）跳过 prefix，用于跨环境共享凭据；
// - 严禁出现 ".." 路径穿越段。
func parseTarget(raw, prefix string) (parsedTarget, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedTarget{}, fmt.Errorf("%w: empty kms target", ErrInvalidTarget)
	}

	// 先切分 #json-key（RFC 3986：Fragment 位于最后）
	beforeFrag, jsonKey, _ := strings.Cut(trimmed, "#")
	// 再切分 ?version=<stage>
	rawName, queryStr, hasQuery := strings.Cut(beforeFrag, "?")

	rawName = strings.TrimSpace(rawName)
	if rawName == "" {
		return parsedTarget{}, fmt.Errorf("%w: empty secret name in %q", ErrInvalidTarget, raw)
	}

	stage := defaultStage
	if hasQuery {
		vals, err := url.ParseQuery(queryStr)
		if err != nil {
			return parsedTarget{}, fmt.Errorf("%w: invalid query %q: %w", ErrInvalidTarget, queryStr, err)
		}
		if v := strings.TrimSpace(vals.Get("version")); v != "" {
			stage = v
		}
	}

	secretName, err := resolveSecretName(rawName, prefix)
	if err != nil {
		return parsedTarget{}, err
	}

	return parsedTarget{
		secretName:   secretName,
		versionStage: stage,
		jsonKey:      strings.TrimSpace(jsonKey),
	}, nil
}

func resolveSecretName(rawName, prefix string) (string, error) {
	if hasDotDotSegment(rawName) {
		return "", fmt.Errorf("%w: path traversal is forbidden in %q", ErrInvalidTarget, rawName)
	}
	if strings.HasPrefix(rawName, "/") {
		abs := strings.TrimLeft(rawName, "/")
		if abs == "" {
			return "", fmt.Errorf("%w: empty absolute secret name %q", ErrInvalidTarget, rawName)
		}
		return abs, nil
	}
	if prefix == "" {
		return rawName, nil
	}
	return prefix + rawName, nil
}

func hasDotDotSegment(name string) bool {
	for seg := range strings.SplitSeq(name, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func normalizePrefix(raw string) string {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	return trimmed + "/"
}

// extractJSONScalar 使用 json.NewDecoder + UseNumber() 提取标量字段，防大整数转 float64 失真。
func extractJSONScalar(rawData, key, secretName string) (string, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(rawData)))
	dec.UseNumber()

	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return "", fmt.Errorf("%w: secret %q is not a valid json object: %w", ErrSecretKeyNotFound, secretName, err)
	}

	val, ok := obj[key]
	if !ok || val == nil {
		return "", fmt.Errorf("%w: key %q missing or null in secret %q", ErrSecretKeyNotFound, key, secretName)
	}

	switch typed := val.(type) {
	case string:
		return typed, nil
	case json.Number:
		return typed.String(), nil
	case bool:
		return strconv.FormatBool(typed), nil
	default:
		return "", fmt.Errorf("%w: key %q in secret %q must be scalar", ErrSecretKeyNotFound, key, secretName)
	}
}

func normalizeAndValidateConfig(cfg Config) (Config, error) {
	cfg.RegionID = strings.TrimSpace(cfg.RegionID)
	cfg.Endpoint = normalizeEndpoint(cfg.Endpoint)
	cfg.CAFile = strings.TrimSpace(cfg.CAFile)
	cfg.ClientKeyFile = strings.TrimSpace(cfg.ClientKeyFile)
	cfg.ClientKeyPasswordFile = strings.TrimSpace(cfg.ClientKeyPasswordFile)
	cfg.Prefix = strings.TrimSpace(cfg.Prefix)

	if cfg.Endpoint == "" && cfg.RegionID == "" {
		return Config{}, fmt.Errorf("%w: endpoint or region_id is required", ErrInvalidConfig)
	}
	if cfg.CAFile == "" && cfg.RegionID == "" {
		return Config{}, fmt.Errorf("%w: region_id is required when ca_file is empty (needed for built-in CA lookup)", ErrInvalidConfig)
	}
	if cfg.ClientKeyFile == "" {
		return Config{}, fmt.Errorf("%w: client_key_file is required for client_key auth", ErrInvalidConfig)
	}
	if cfg.ClientKeyPasswordFile == "" && cfg.ClientKeyPassword == "" {
		return Config{}, fmt.Errorf("%w: client_key_password_file or client_key_password is required", ErrInvalidConfig)
	}
	if hasDotDotSegment(cfg.Prefix) {
		return Config{}, fmt.Errorf("%w: invalid prefix %q", ErrInvalidConfig, cfg.Prefix)
	}
	return cfg, nil
}

func normalizeEndpoint(raw string) string {
	ep := strings.TrimSpace(raw)
	ep = strings.TrimPrefix(ep, "https://")
	ep = strings.TrimPrefix(ep, "http://")
	return strings.TrimRight(ep, "/")
}

func defaultSecretClientBuilder(cfg Config) (secretClient, func(), error) {
	passFile := cfg.ClientKeyPasswordFile
	var cleanup func()

	if passFile == "" {
		tmpPath, err := writeTempPasswordFile(cfg.ClientKeyPassword)
		if err != nil {
			return nil, nil, err
		}
		passFile = tmpPath
		cleanup = func() {
			_ = os.Remove(tmpPath)
		}
	}

	regionInfo := buildRegionInfo(cfg)
	client := service.NewDefaultSecretManagerClientBuilder().
		Standard().
		WithClientKey(cfg.ClientKeyFile, passFile).
		AddRegionInfo(regionInfo).
		Build()

	if err := client.Init(); err != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, nil, err
	}
	return client, cleanup, nil
}

func buildRegionInfo(cfg Config) *models.RegionInfo {
	if cfg.CAFile != "" {
		return models.NewRegionInfoWithCaFilePath(cfg.RegionID, cfg.Endpoint, cfg.CAFile)
	}
	if cfg.Endpoint != "" {
		return models.NewRegionInfoWithVpcEndpoint(cfg.RegionID, true, cfg.Endpoint)
	}
	return models.NewRegionInfoWithRegionId(cfg.RegionID)
}

func writeTempPasswordFile(password string) (string, error) {
	f, err := os.CreateTemp("", "gox-alikms-pass-*")
	if err != nil {
		return "", fmt.Errorf("create temp password file: %w", err)
	}
	tmpPath := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("chmod temp password file: %w", err)
	}
	if _, err := f.WriteString(password); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("write temp password file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close temp password file: %w", err)
	}
	return tmpPath, nil
}

// sanitizeKMSError 仅保留阿里云 SDKError 的 Code 与脱敏消息，绝不透传完整响应 Data。
func sanitizeKMSError(secretName string, err error) error {
	var sdkErr *tea.SDKError
	if errors.As(err, &sdkErr) {
		return fmt.Errorf("gox/config/resolver/alikms: get secret %q failed (code=%s, status=%d)",
			secretName, tea.StringValue(sdkErr.Code), tea.IntValue(sdkErr.StatusCode))
	}
	return fmt.Errorf("gox/config/resolver/alikms: get secret %q: %w", secretName, err)
}
