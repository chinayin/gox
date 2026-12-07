package config

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/v2"
)

// Loader 无状态配置加载器（基于 koanf/v2）。
// 实例创建后不可变，支持多 goroutine 并发安全调用 Load / LoadContext / Render；
// 若通过 WithBootFile 装配了远端插件，退出前请调用 Close() 释放底层连接与临时文件。
type Loader struct {
	cfg loaderConfig

	bootMu        sync.Mutex
	bootLoaded    bool
	bootClosed    bool
	bootProviders []Provider
	bootResolvers []Resolver
	bootErr       error
}

var _ io.Closer = (*Loader)(nil)

// NewLoader 创建配置加载器。
func NewLoader(opts ...Option) *Loader {
	cfg := defaultLoaderConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Loader{cfg: cfg}
}

// Load 便捷加载入口，等价于 LoadContext(context.Background(), path, target)。
func (l *Loader) Load(path string, target any) error {
	return l.LoadContext(context.Background(), path, target)
}

// LoadContext 带上下文执行完整配置加载管线：
// 1. DefaultYAML -> 2. 主文件 -> 3. OverlayFiles -> 4. 远端 Provider -> 5. .local 覆盖
// -> 6. 配置层 ${scheme:target} 单次展开 -> 7. 环境变量覆写（按需展开）
// -> 8. mapstructure/v2 严格反序列化（含报错脱敏） -> 9. Validatable.Validate()。
func (l *Loader) LoadContext(ctx context.Context, path string, target any) error {
	if err := validateTarget(target); err != nil {
		return err
	}

	raw, session, err := l.buildTree(ctx, path)
	if err != nil {
		return err
	}

	if err := decodeMapToStruct(raw, target, l.cfg.tagName, l.cfg.strictKeys); err != nil {
		return sanitizeError(ErrUnmarshalFailed, err, session.taintedValues)
	}

	if validatable, ok := target.(Validatable); ok {
		if err := validatable.Validate(); err != nil {
			wrapped := fmt.Errorf("%w: %w", ErrValidationFailed, err)
			return sanitizeError(ErrValidationFailed, wrapped, session.taintedValues)
		}
	}

	return nil
}

// Render 执行全量配置层合并与 ${scheme:target} 解析，返回独立深拷贝的配置树。
func (l *Loader) Render(ctx context.Context, path string) (map[string]any, error) {
	raw, _, err := l.buildTree(ctx, path)
	if err != nil {
		return nil, err
	}
	return cloneMapDeep(raw), nil
}

// RenderRedacted 返回脱敏后的配置树（遮蔽全部经 ${...} 解析的字段及敏感关键字字段），
// 适用于启动诊断输出与日志排查。
func (l *Loader) RenderRedacted(ctx context.Context, path string) (map[string]any, error) {
	raw, session, err := l.buildTree(ctx, path)
	if err != nil {
		return nil, err
	}
	return redactTree(raw, session.taintedPaths), nil
}

// LoadDirectory 泛型目录加载：加载 dir 下全部非 .local 的 .yaml/.yml/.json 配置文件。
// 保留原生哨兵错误链（校验失败只命中 ErrValidationFailed，不误命中 ErrReadFailed）。
func LoadDirectory[T any](ctx context.Context, l *Loader, dir string) ([]*T, error) {
	if l == nil {
		l = NewLoader()
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: read dir %q: %w", ErrReadFailed, dir, err)
	}

	configs := make([]*T, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !isConfigFile(name) || isLocalConfig(name) {
			continue
		}

		cfgPath := filepath.Join(dir, name)
		cfg := new(T)
		if err := l.LoadContext(ctx, cfgPath, cfg); err != nil {
			return nil, fmt.Errorf("file %q: %w", cfgPath, err)
		}
		configs = append(configs, cfg)
	}

	if len(configs) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, dir)
	}
	return configs, nil
}

// Close 幂等关闭由 WithBootFile 自动装配的 Provider / Resolver（实现 io.Closer 者）。
// 显式通过 WithProvider / WithResolver 传入的外部实例仍由调用方自行管理生命周期。
func (l *Loader) Close() error {
	l.bootMu.Lock()
	if l.bootClosed {
		l.bootMu.Unlock()
		return nil
	}
	l.bootClosed = true
	providers := l.bootProviders
	resolvers := l.bootResolvers
	l.bootProviders = nil
	l.bootResolvers = nil
	l.bootMu.Unlock()

	var errs []error
	for _, p := range providers {
		if closer, ok := p.(io.Closer); ok {
			if err := closer.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	for _, r := range resolvers {
		if closer, ok := r.(io.Closer); ok {
			if err := closer.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func (l *Loader) buildTree(ctx context.Context, path string) (map[string]any, *resolveSession, error) {
	timeout := l.cfg.timeout

	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	providers, resolvers, err := l.preparePlugins(ctx)
	if err != nil {
		return nil, nil, err
	}

	k := koanf.New(defaultDelim)

	// 按优先级合并配置层（DefaultYAML < 主文件 < OverlayFiles < Providers < .local）
	if err := l.mergeBaseLayers(ctx, k, path, providers); err != nil {
		return nil, nil, err
	}

	// 配置层 ${scheme:target} 单次非递归展开
	raw := cloneMapDeep(k.Raw())
	session := newResolveSession(resolvers)
	if err := session.resolveMap(ctx, raw, ""); err != nil {
		return nil, nil, err
	}

	// 环境变量覆写（默认不触发 ${...} 展开，开启 WithAllowEnvRef 时仅展开新增 Env 层）
	if err := l.applyEnvOverrides(ctx, raw, session, resolvers); err != nil {
		return nil, nil, err
	}

	return raw, session, nil
}

func (l *Loader) preparePlugins(ctx context.Context) ([]Provider, []Resolver, error) {
	bootProviders, bootResolvers, err := l.ensureBootPlugins(ctx)
	if err != nil {
		return nil, nil, err
	}

	providers := make([]Provider, 0, len(bootProviders)+len(l.cfg.providers))
	providers = append(providers, bootProviders...)
	providers = append(providers, l.cfg.providers...)

	// 内置零依赖 Resolver（最低优先级） -> boot.yaml 引导 Resolver -> 显式注入 Resolver（最高优先级）
	resolvers := make([]Resolver, 0, 2+len(bootResolvers)+len(l.cfg.resolvers))
	resolvers = append(resolvers, newSecretFileResolver(l.cfg.fileResolverRoots), envResolver{})
	resolvers = append(resolvers, bootResolvers...)
	resolvers = append(resolvers, l.cfg.resolvers...)

	return providers, resolvers, nil
}

func (l *Loader) ensureBootPlugins(ctx context.Context) ([]Provider, []Resolver, error) {
	if l.cfg.bootFile == "" {
		return nil, nil, nil
	}

	l.bootMu.Lock()
	defer l.bootMu.Unlock()

	if l.bootClosed {
		return nil, nil, errors.New("gox/config: loader already closed")
	}
	if !l.bootLoaded {
		l.bootProviders, l.bootResolvers, l.bootErr = loadBootPlugins(ctx, l.cfg.bootFile, l.cfg)
		l.bootLoaded = true
	}
	if l.bootErr != nil {
		return nil, nil, l.bootErr
	}
	return l.bootProviders, l.bootResolvers, nil
}

func (l *Loader) mergeBaseLayers(ctx context.Context, k *koanf.Koanf, path string, providers []Provider) error {
	if len(l.cfg.defaultYAML) > 0 {
		if err := mergeParsedBytes(k, l.cfg.defaultYAML, FormatYAML); err != nil {
			return err
		}
	}
	if err := l.mergeMainFile(k, path); err != nil {
		return err
	}
	for _, overlay := range l.cfg.overlayFiles {
		if err := mergeFile(k, overlay); err != nil {
			return err
		}
	}
	if err := mergeProviders(ctx, k, providers); err != nil {
		return err
	}
	return l.mergeLocalFile(k, path)
}

func mergeProviders(ctx context.Context, k *koanf.Koanf, providers []Provider) error {
	for _, p := range providers {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: provider %q: %w", ErrReadFailed, p.Name(), err)
		}
		data, err := p.Load(ctx)
		if err != nil {
			return fmt.Errorf("%w: provider %q: %w", ErrReadFailed, p.Name(), err)
		}
		if err := mergeParsedBytes(k, data, p.Format()); err != nil {
			return fmt.Errorf("provider %q: %w", p.Name(), err)
		}
	}
	return nil
}

func (l *Loader) mergeLocalFile(k *koanf.Koanf, path string) error {
	if l.cfg.disableLocalFile || path == "" {
		return nil
	}
	localPath := getLocalConfigPath(path)
	if !fileExists(localPath) {
		return nil
	}
	return mergeFile(k, localPath)
}

func (l *Loader) mergeMainFile(k *koanf.Koanf, path string) error {
	if strings.TrimSpace(path) == "" {
		if l.cfg.optionalFile {
			return nil
		}
		return fmt.Errorf("%w: empty config path", ErrReadFailed)
	}

	// #nosec G304 -- path 来自调用方显式传入的配置文件路径
	data, err := os.ReadFile(path)
	if err != nil {
		if l.cfg.optionalFile && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("%w: %s: %w", ErrReadFailed, path, err)
	}
	return mergeParsedBytes(k, data, detectFormatByPath(path))
}

func (l *Loader) applyEnvOverrides(
	ctx context.Context,
	raw map[string]any,
	session *resolveSession,
	resolvers []Resolver,
) error {
	if l.cfg.disableEnv {
		return nil
	}

	envTree := collectEnvOverrides(currentEnviron(), raw, l.cfg.envPrefix, l.cfg.envDelimiter)
	if len(envTree) == 0 {
		return nil
	}

	if l.cfg.allowEnvRef {
		envSession := newResolveSession(resolvers)
		if err := envSession.resolveMap(ctx, envTree, ""); err != nil {
			return err
		}
		mergeTainted(session, envSession)
	}

	// 使用空分隔符防止含 "." 的动态 map key 被错误拆分层级
	merged := koanf.New(defaultDelim)
	if err := merged.Load(confmap.Provider(raw, ""), nil); err != nil {
		return fmt.Errorf("%w: reload resolved map: %w", ErrMergeFailed, err)
	}
	if err := merged.Load(confmap.Provider(envTree, ""), nil); err != nil {
		return fmt.Errorf("%w: merge env overrides: %w", ErrMergeFailed, err)
	}

	clear(raw)
	for key, val := range merged.Raw() {
		raw[key] = val
	}
	return nil
}

func mergeFile(k *koanf.Koanf, path string) error {
	// #nosec G304 -- path 来自调用方显式传入或同目录 .local 配置文件路径
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrReadFailed, path, err)
	}
	return mergeParsedBytes(k, data, detectFormatByPath(path))
}

func mergeParsedBytes(k *koanf.Koanf, data []byte, format Format) error {
	parsed, err := parseBytes(data, format)
	if err != nil {
		return err
	}
	if len(parsed) == 0 {
		return nil
	}
	cleaned := stripNilMapOverrides(parsed, k.Raw())
	if err := k.Load(confmap.Provider(cleaned, ""), nil); err != nil {
		return fmt.Errorf("%w: %w", ErrMergeFailed, err)
	}
	return nil
}

func getLocalConfigPath(configPath string) string {
	ext := filepath.Ext(configPath)
	base := strings.TrimSuffix(configPath, ext)
	return base + ".local" + ext
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isConfigFile(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".yaml" || ext == ".yml" || ext == ".json"
}

func isLocalConfig(filename string) bool {
	lower := strings.ToLower(filename)
	return strings.HasSuffix(lower, ".local.yaml") ||
		strings.HasSuffix(lower, ".local.yml") ||
		strings.HasSuffix(lower, ".local.json")
}
