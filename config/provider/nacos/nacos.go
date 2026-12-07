package nacos

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chinayin/gox/config"
	"github.com/nacos-group/nacos-sdk-go/v2/clients"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

const (
	defaultGroup       = "DEFAULT_GROUP"
	defaultPort        = 8848
	defaultTimeout     = 10 * time.Second
	defaultCloseBudget = 2 * time.Second
	defaultLogLevel    = "warn"
)

// Config 定义 Nacos Provider 连接与拉取配置。
// 支持自建开源 Nacos（Addrs + Username/Password）与阿里云 MSE Nacos（Endpoint/Addrs + AccessKey/SecretKey/RamRoleName）。
type Config struct {
	Addrs       []string      `mapstructure:"addrs"`         // 服务地址列表（如 "127.0.0.1:8848" 或 "https://mse-xxx.nacos.aliyuncs.com:8848"）
	Endpoint    string        `mapstructure:"endpoint"`      // 可选：阿里云 MSE Endpoint（与 Addrs 二选一）
	RegionID    string        `mapstructure:"region_id"`     // 可选：阿里云 MSE 区域 ID（如 "cn-hangzhou"）
	Namespace   string        `mapstructure:"namespace"`     // Nacos Namespace ID
	Group       string        `mapstructure:"group"`         // Nacos Group，默认 DEFAULT_GROUP
	DataID      string        `mapstructure:"data_id"`       // Nacos DataID（必填）
	Format      config.Format `mapstructure:"format"`        // 载荷格式：yaml(默认) / json
	Username    string        `mapstructure:"username"`      // 自建 Nacos basic 鉴权用户名
	Password    string        `mapstructure:"password"`      // 自建 Nacos basic 鉴权密码
	AccessKey   string        `mapstructure:"access_key"`    // 阿里云 MSE AccessKey
	SecretKey   string        `mapstructure:"secret_key"`    // 阿里云 MSE SecretKey
	RAMRoleName string        `mapstructure:"ram_role_name"` // 阿里云 ECS RAM Role 名称
	Timeout     time.Duration `mapstructure:"timeout"`       // SDK 请求超时，默认 10s
	CacheDir    string        `mapstructure:"cache_dir"`     // SDK 缓存目录，默认 os.TempDir()/gox-nacos-cache
	LogDir      string        `mapstructure:"log_dir"`       // SDK 日志目录，默认 os.TempDir()/gox-nacos-log
	LogLevel    string        `mapstructure:"log_level"`     // SDK 日志级别，默认 warn
}

// configFetcher 抽象官方 IConfigClient 的最小接口，便于离线单元测试。
type configFetcher interface {
	GetConfig(param vo.ConfigParam) (string, error)
	CloseClient()
}

type clientBuilder func(cfg Config) (configFetcher, error)

// Provider 基于官方 nacos-sdk-go/v2 实现 config.Provider 与 io.Closer。
type Provider struct {
	cfg     Config
	builder clientBuilder

	mu     sync.Mutex
	client configFetcher
	closed bool
}

var (
	_ config.Provider = (*Provider)(nil)
	_ io.Closer       = (*Provider)(nil)
)

func init() {
	config.RegisterProviderFactory("nacos", func(_ context.Context) (config.Provider, error) {
		return NewProviderFromEnv()
	})
}

// NewProvider 使用显式 Config 创建 Nacos 配置提供者。
func NewProvider(cfg Config) (*Provider, error) {
	normalized, err := normalizeAndValidateConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &Provider{
		cfg:     normalized,
		builder: defaultClientBuilder,
	}, nil
}

// NewProviderFromEnv 从 CONFIG_NACOS_* 环境变量读取配置并创建 Nacos Provider。
func NewProviderFromEnv() (*Provider, error) {
	cfg := Config{
		Addrs:       splitCSV(os.Getenv("CONFIG_NACOS_ADDR")),
		Endpoint:    strings.TrimSpace(os.Getenv("CONFIG_NACOS_ENDPOINT")),
		RegionID:    strings.TrimSpace(os.Getenv("CONFIG_NACOS_REGION")),
		Namespace:   strings.TrimSpace(os.Getenv("CONFIG_NACOS_NAMESPACE")),
		Group:       strings.TrimSpace(os.Getenv("CONFIG_NACOS_GROUP")),
		DataID:      strings.TrimSpace(os.Getenv("CONFIG_NACOS_DATAID")),
		Format:      config.Format(strings.ToLower(strings.TrimSpace(os.Getenv("CONFIG_NACOS_FORMAT")))),
		Username:    strings.TrimSpace(os.Getenv("CONFIG_NACOS_USERNAME")),
		Password:    os.Getenv("CONFIG_NACOS_PASSWORD"),
		AccessKey:   strings.TrimSpace(os.Getenv("CONFIG_NACOS_ACCESS_KEY")),
		SecretKey:   os.Getenv("CONFIG_NACOS_SECRET_KEY"),
		RAMRoleName: strings.TrimSpace(os.Getenv("CONFIG_NACOS_RAM_ROLE")),
		CacheDir:    strings.TrimSpace(os.Getenv("CONFIG_NACOS_CACHE_DIR")),
		LogDir:      strings.TrimSpace(os.Getenv("CONFIG_NACOS_LOG_DIR")),
		LogLevel:    strings.TrimSpace(os.Getenv("CONFIG_NACOS_LOG_LEVEL")),
	}
	if rawTimeout := strings.TrimSpace(os.Getenv("CONFIG_NACOS_TIMEOUT")); rawTimeout != "" {
		d, err := time.ParseDuration(rawTimeout)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid CONFIG_NACOS_TIMEOUT %q: %w", ErrInvalidConfig, rawTimeout, err)
		}
		cfg.Timeout = d
	}
	return NewProvider(cfg)
}

// Name 返回用于日志与错误上下文的 Provider 标识。
func (p *Provider) Name() string {
	return fmt.Sprintf("nacos:%s/%s/%s", p.cfg.Namespace, p.cfg.Group, p.cfg.DataID)
}

// Format 返回配置载荷格式（默认 FormatYAML）。
func (p *Provider) Format() config.Format {
	return p.cfg.Format
}

// Load 从 Nacos 拉取配置原始字节，严格遵守 ctx 取消与超时。
func (p *Provider) Load(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	client, err := p.getOrCreateClient()
	if err != nil {
		return nil, err
	}

	type fetchResult struct {
		content string
		err     error
	}
	ch := make(chan fetchResult, 1)
	go func() {
		content, fetchErr := client.GetConfig(vo.ConfigParam{
			DataId: p.cfg.DataID,
			Group:  p.cfg.Group,
		})
		ch <- fetchResult{content: content, err: fetchErr}
	}()

	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("gox/config/provider/nacos: load %s: %w", p.cfg.DataID, ctx.Err())
	case res := <-ch:
		if res.err != nil {
			return nil, fmt.Errorf("gox/config/provider/nacos: get config %s: %w", p.cfg.DataID, res.err)
		}
		if strings.TrimSpace(res.content) == "" {
			return nil, fmt.Errorf("%w: data_id=%s group=%s", ErrEmptyContent, p.cfg.DataID, p.cfg.Group)
		}
		return []byte(res.content), nil
	}
}

// Close 幂等关闭底层 Nacos 客户端；带超时保护以规避 SDK 在断网状态下 CloseClient 阻塞问题。
func (p *Provider) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	client := p.client
	p.client = nil
	p.mu.Unlock()

	if client == nil {
		return nil
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		client.CloseClient()
	}()

	timer := time.NewTimer(defaultCloseBudget)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
	return nil
}

func (p *Provider) getOrCreateClient() (configFetcher, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return nil, fmt.Errorf("gox/config/provider/nacos: provider already closed")
	}
	if p.client != nil {
		return p.client, nil
	}

	client, err := p.builder(p.cfg)
	if err != nil {
		return nil, fmt.Errorf("gox/config/provider/nacos: init client: %w", err)
	}
	p.client = client
	return client, nil
}

func defaultClientBuilder(cfg Config) (configFetcher, error) {
	serverConfigs, err := buildServerConfigs(cfg.Addrs)
	if err != nil {
		return nil, err
	}
	clientConfig := buildClientConfig(cfg)
	return clients.NewConfigClient(vo.NacosClientParam{
		ClientConfig:  clientConfig,
		ServerConfigs: serverConfigs,
	})
}

func buildClientConfig(cfg Config) *constant.ClientConfig {
	var timeoutMs uint64
	if ms := cfg.Timeout.Milliseconds(); ms > 0 {
		timeoutMs = uint64(ms)
	}
	cc := &constant.ClientConfig{
		NamespaceId:         cfg.Namespace,
		Endpoint:            cfg.Endpoint,
		RegionId:            cfg.RegionID,
		AccessKey:           cfg.AccessKey,
		SecretKey:           cfg.SecretKey,
		Username:            cfg.Username,
		Password:            cfg.Password,
		TimeoutMs:           timeoutMs,
		NotLoadCacheAtStart: true, // 禁止启动时静默读取旧本地缓存
		DisableUseSnapShot:  true, // 远端不可达时直接失败，严禁静默回退脏快照
		CacheDir:            cfg.CacheDir,
		LogDir:              cfg.LogDir,
		LogLevel:            cfg.LogLevel,
	}
	if cfg.RAMRoleName != "" {
		cc.RamConfig = &constant.RamConfig{
			RamRoleName:       cfg.RAMRoleName,
			SignatureRegionId: cfg.RegionID,
		}
	}
	return cc
}

func buildServerConfigs(addrs []string) ([]constant.ServerConfig, error) {
	if len(addrs) == 0 {
		return nil, nil
	}
	servers := make([]constant.ServerConfig, 0, len(addrs))
	for _, raw := range addrs {
		sc, err := parseServerAddr(raw)
		if err != nil {
			return nil, err
		}
		servers = append(servers, sc)
	}
	return servers, nil
}

func parseServerAddr(raw string) (constant.ServerConfig, error) {
	addr := strings.TrimSpace(raw)
	scheme := "http"
	if !strings.Contains(addr, "://") {
		addr = scheme + "://" + addr
	}

	u, err := url.Parse(addr)
	if err != nil || u.Hostname() == "" {
		return constant.ServerConfig{}, fmt.Errorf("%w: invalid addr %q", ErrInvalidConfig, raw)
	}

	port := uint64(defaultPort)
	if portStr := u.Port(); portStr != "" {
		parsed, parseErr := strconv.ParseUint(portStr, 10, 16)
		if parseErr != nil || parsed == 0 {
			return constant.ServerConfig{}, fmt.Errorf("%w: invalid port in addr %q", ErrInvalidConfig, raw)
		}
		port = parsed
	}

	opts := []constant.ServerOption{
		constant.WithScheme(u.Scheme),
	}
	if ctxPath := strings.TrimSuffix(u.Path, "/"); ctxPath != "" {
		opts = append(opts, constant.WithContextPath(ctxPath))
	}

	return *constant.NewServerConfig(u.Hostname(), port, opts...), nil
}

func normalizeAndValidateConfig(cfg Config) (Config, error) {
	cfg.Addrs = filterEmpty(cfg.Addrs)
	cfg.Endpoint = strings.TrimSpace(cfg.Endpoint)
	cfg.DataID = strings.TrimSpace(cfg.DataID)
	cfg.Group = strings.TrimSpace(cfg.Group)

	if len(cfg.Addrs) == 0 && cfg.Endpoint == "" {
		return Config{}, fmt.Errorf("%w: either addrs or endpoint is required", ErrInvalidConfig)
	}
	if cfg.DataID == "" {
		return Config{}, fmt.Errorf("%w: data_id is required", ErrInvalidConfig)
	}
	if cfg.Group == "" {
		cfg.Group = defaultGroup
	}
	if cfg.Format == "" {
		cfg.Format = config.FormatYAML
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.CacheDir == "" {
		cfg.CacheDir = filepath.Join(os.TempDir(), "gox-nacos-cache")
	}
	if cfg.LogDir == "" {
		cfg.LogDir = filepath.Join(os.TempDir(), "gox-nacos-log")
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = defaultLogLevel
	}
	return cfg, nil
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return filterEmpty(strings.Split(raw, ","))
}

func filterEmpty(items []string) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
