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
// 支持自建开源 Nacos（Addrs + Username/Password）与阿里云 MSE Nacos（Endpoint/Addrs + AccessKey/SecretKey/RAMRoleName）。
type Config struct {
	Addrs                 []string      `mapstructure:"addrs"`                   // 服务地址列表（如 "127.0.0.1:8848" 或 "https://mse-xxx.nacos.aliyuncs.com:8848"）
	Endpoint              string        `mapstructure:"endpoint"`                // 可选：阿里云 MSE Endpoint（与 Addrs 二选一）
	RegionID              string        `mapstructure:"region_id"`               // 可选：阿里云 MSE 区域 ID（如 "cn-hangzhou"）
	Namespace             string        `mapstructure:"namespace"`               // Nacos Namespace ID
	Group                 string        `mapstructure:"group"`                   // Nacos Group，默认 DEFAULT_GROUP
	DataID                string        `mapstructure:"data_id"`                 // 单配置 DataID（与 DataIDs 二选一或组合使用）
	DataIDs               []string      `mapstructure:"data_ids"`                // 多配置 DataID 列表（按顺序从低到高深合并）
	Format                config.Format `mapstructure:"format"`                  // 可选：强制指定格式（yaml / json）；留空按 DataID 后缀推断，默认 yaml
	Username              string        `mapstructure:"username"`                // 自建 Nacos basic 鉴权用户名
	Password              string        `mapstructure:"password"`                // 自建 Nacos basic 鉴权密码
	AccessKey             string        `mapstructure:"access_key"`              // 阿里云 MSE AccessKey
	SecretKey             string        `mapstructure:"secret_key"`              // 阿里云 MSE SecretKey
	RAMRoleName           string        `mapstructure:"ram_role_name"`           // 阿里云 ECS RAM Role 名称
	Timeout               time.Duration `mapstructure:"timeout"`                 // SDK 请求超时，默认 10s
	AllowSnapshotFallback bool          `mapstructure:"allow_snapshot_fallback"` // 是否允许 Nacos 不可达时回退读取本地磁盘快照；默认 false（K8s 场景推荐 Fail-Fast）
	CacheDir              string        `mapstructure:"cache_dir"`               // SDK 缓存/快照目录，默认 os.TempDir()/gox-nacos-cache
	LogDir                string        `mapstructure:"log_dir"`                 // SDK 日志目录，默认 os.TempDir()/gox-nacos-log
	LogLevel              string        `mapstructure:"log_level"`               // SDK 日志级别，默认 warn
}

// configFetcher 抽象官方 IConfigClient 的最小接口，便于离线单元测试。
type configFetcher interface {
	GetConfig(param vo.ConfigParam) (string, error)
	CloseClient()
}

type clientBuilder func(cfg Config) (configFetcher, error)

// sharedClient 供同一组多 data_ids Provider 复用单一底层 Nacos 连接，并在最后一个 Provider 关闭时释放。
type sharedClient struct {
	cfg     Config
	builder clientBuilder

	mu     sync.Mutex
	refs   int
	client configFetcher
	closed bool
}

func (s *sharedClient) getOrCreate() (configFetcher, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil, fmt.Errorf("gox/config/provider/nacos: provider already closed")
	}
	if s.client != nil {
		return s.client, nil
	}

	client, err := s.builder(s.cfg)
	if err != nil {
		return nil, fmt.Errorf("gox/config/provider/nacos: init client: %w", err)
	}
	s.client = client
	return client, nil
}

func (s *sharedClient) release() {
	s.mu.Lock()
	s.refs--
	if s.refs > 0 || s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	client := s.client
	s.client = nil
	s.mu.Unlock()

	if client == nil {
		return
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
}

// Provider 基于官方 nacos-sdk-go/v2 实现 config.Provider 与 io.Closer。
type Provider struct {
	cfg    Config
	dataID string
	format config.Format
	shared *sharedClient

	mu     sync.Mutex
	closed bool
}

var (
	_ config.Provider = (*Provider)(nil)
	_ io.Closer       = (*Provider)(nil)
)

func init() {
	config.RegisterProviderFactory("nacos", func(_ context.Context, raw map[string]any) ([]config.Provider, error) {
		var cfg Config
		if err := config.DecodeMap(raw, &cfg); err != nil {
			return nil, err
		}
		ps, err := NewProviders(cfg)
		if err != nil {
			return nil, err
		}
		out := make([]config.Provider, len(ps))
		for i, p := range ps {
			out[i] = p
		}
		return out, nil
	})
}

// NewProvider 使用显式 Config 创建单个 DataID 的 Nacos 配置提供者。
// 若配置了多个 DataIDs，请使用 NewProviders。
func NewProvider(cfg Config) (*Provider, error) {
	ps, err := NewProviders(cfg)
	if err != nil {
		return nil, err
	}
	if len(ps) > 1 {
		return nil, fmt.Errorf("%w: multiple data_ids configured, use NewProviders instead", ErrInvalidConfig)
	}
	return ps[0], nil
}

// NewProviders 使用显式 Config 创建一个或多个 Nacos 配置提供者（按 DataIDs 顺序合并，共享单一底层连接）。
func NewProviders(cfg Config) ([]*Provider, error) {
	normalized, dataIDs, err := normalizeAndValidateConfig(cfg)
	if err != nil {
		return nil, err
	}
	shared := &sharedClient{
		cfg:     normalized,
		builder: defaultClientBuilder,
		refs:    len(dataIDs),
	}

	providers := make([]*Provider, 0, len(dataIDs))
	for _, id := range dataIDs {
		providers = append(providers, &Provider{
			cfg:    normalized,
			dataID: id,
			format: resolveFormat(normalized.Format, id),
			shared: shared,
		})
	}
	return providers, nil
}

// Name 返回用于日志与错误上下文的 Provider 标识。
func (p *Provider) Name() string {
	return fmt.Sprintf("nacos:%s/%s/%s", p.cfg.Namespace, p.cfg.Group, p.dataID)
}

// Format 返回配置载荷格式（默认按后缀推断或 FormatYAML）。
func (p *Provider) Format() config.Format {
	return p.format
}

// Load 从 Nacos 拉取配置原始字节至内存，严格遵守 ctx 取消与超时。
func (p *Provider) Load(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	p.mu.Lock()
	isClosed := p.closed
	p.mu.Unlock()
	if isClosed {
		return nil, fmt.Errorf("gox/config/provider/nacos: provider already closed")
	}

	client, err := p.shared.getOrCreate()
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
			DataId: p.dataID,
			Group:  p.cfg.Group,
		})
		ch <- fetchResult{content: content, err: fetchErr}
	}()

	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("gox/config/provider/nacos: load %s: %w", p.dataID, ctx.Err())
	case res := <-ch:
		if res.err != nil {
			return nil, fmt.Errorf("gox/config/provider/nacos: get config %s: %w", p.dataID, res.err)
		}
		if strings.TrimSpace(res.content) == "" {
			return nil, fmt.Errorf("%w: data_id=%s group=%s", ErrEmptyContent, p.dataID, p.cfg.Group)
		}
		return []byte(res.content), nil
	}
}

// Close 幂等关闭底层 Nacos 客户端；多 data_ids 共享连接时在最后一个 Provider 关闭时释放，
// 并带超时保护以规避 SDK 在断网状态下 CloseClient 阻塞问题。
func (p *Provider) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()

	p.shared.release()
	return nil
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
	disableSnapshot := !cfg.AllowSnapshotFallback
	cc := &constant.ClientConfig{
		NamespaceId:         cfg.Namespace,
		Endpoint:            cfg.Endpoint,
		RegionId:            cfg.RegionID,
		AccessKey:           cfg.AccessKey,
		SecretKey:           cfg.SecretKey,
		Username:            cfg.Username,
		Password:            cfg.Password,
		TimeoutMs:           timeoutMs,
		NotLoadCacheAtStart: disableSnapshot,
		DisableUseSnapShot:  disableSnapshot,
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

func normalizeAndValidateConfig(cfg Config) (Config, []string, error) {
	cfg.Addrs = filterEmpty(cfg.Addrs)
	cfg.Endpoint = strings.TrimSpace(cfg.Endpoint)
	cfg.DataID = strings.TrimSpace(cfg.DataID)
	cfg.DataIDs = filterEmpty(cfg.DataIDs)
	cfg.Group = strings.TrimSpace(cfg.Group)

	if len(cfg.Addrs) == 0 && cfg.Endpoint == "" {
		return Config{}, nil, fmt.Errorf("%w: either addrs or endpoint is required", ErrInvalidConfig)
	}

	dataIDs := collectDataIDs(cfg.DataID, cfg.DataIDs)
	if len(dataIDs) == 0 {
		return Config{}, nil, fmt.Errorf("%w: data_id or data_ids is required", ErrInvalidConfig)
	}

	if cfg.Group == "" {
		cfg.Group = defaultGroup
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
	return cfg, dataIDs, nil
}

func collectDataIDs(single string, list []string) []string {
	out := make([]string, 0, 1+len(list))
	if single != "" {
		out = append(out, single)
	}
	out = append(out, list...)
	return out
}

func resolveFormat(explicit config.Format, dataID string) config.Format {
	if explicit != "" {
		return explicit
	}
	if strings.EqualFold(filepath.Ext(dataID), ".json") {
		return config.FormatJSON
	}
	return config.FormatYAML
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
