package config

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/v2"
)

// ProviderFactory 根据 boot.yaml 中对应区块的原始配置构造一个或多个 Provider 实例。
// 返回空切片或 nil 表示跳过装配。
type ProviderFactory func(ctx context.Context, raw map[string]any) ([]Provider, error)

// ResolverFactory 根据 boot.yaml 中对应区块的原始配置构造 Resolver 实例。
// 返回 (nil, nil) 表示跳过装配。
type ResolverFactory func(ctx context.Context, raw map[string]any) (Resolver, error)

var (
	registryMu        sync.RWMutex
	providerFactories = make(map[string]ProviderFactory)
	resolverFactories = make(map[string]ResolverFactory)
)

// RegisterProviderFactory 注册指定区块名的 Provider 工厂（由驱动子模块在 init() 中调用）。
func RegisterProviderFactory(name string, factory ProviderFactory) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" || factory == nil {
		return
	}
	registryMu.Lock()
	providerFactories[key] = factory
	registryMu.Unlock()
}

// RegisterResolverFactory 注册指定区块名（同时对应占位符 scheme）的 Resolver 工厂（由驱动子模块在 init() 中调用）。
func RegisterResolverFactory(scheme string, factory ResolverFactory) {
	key := strings.ToLower(strings.TrimSpace(scheme))
	if key == "" || factory == nil {
		return
	}
	registryMu.Lock()
	resolverFactories[key] = factory
	registryMu.Unlock()
}

func loadBootPlugins(ctx context.Context, bootPath string, cfg loaderConfig) ([]Provider, []Resolver, error) {
	bootRaw, tainted, err := readBootTree(ctx, bootPath, cfg)
	if err != nil || len(bootRaw) == 0 {
		return nil, nil, err
	}

	var providers []Provider
	var resolvers []Resolver

	for _, name := range slices.Sorted(maps.Keys(bootRaw)) {
		section, active, err := extractBootSection(name, bootRaw[name])
		if err != nil {
			return nil, nil, err
		}
		if !active {
			continue
		}

		ps, r, err := instantiateBootSection(ctx, name, section)
		if err != nil {
			return nil, nil, sanitizeError(err, err, tainted)
		}
		providers = append(providers, ps...)
		if r != nil {
			resolvers = append(resolvers, r)
		}
	}
	return providers, resolvers, nil
}

func readBootTree(ctx context.Context, bootPath string, cfg loaderConfig) (bootRaw map[string]any, tainted []string, err error) {
	if strings.TrimSpace(bootPath) == "" {
		return nil, nil, nil
	}

	// #nosec G304 -- bootPath 来自调用方通过 WithBootFile 显式传入的引导文件路径
	data, err := os.ReadFile(bootPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("%w: boot file %s: %w", ErrReadFailed, bootPath, err)
	}

	k := koanf.New(defaultDelim)
	if err := mergeParsedBytes(k, data, detectFormatByPath(bootPath)); err != nil {
		return nil, nil, fmt.Errorf("boot file %s: %w", bootPath, err)
	}

	if !cfg.disableLocalFile {
		localPath := getLocalConfigPath(bootPath)
		if fileExists(localPath) {
			if err := mergeFile(k, localPath); err != nil {
				return nil, nil, fmt.Errorf("boot local file %s: %w", localPath, err)
			}
		}
	}

	raw := cloneMapDeep(k.Raw())
	// boot.yaml 内仅展开内置零依赖解析器（${env:...} / ${secretfile:...}），便于注入鉴权密码而不落明文
	builtins := []Resolver{newSecretFileResolver(cfg.fileResolverRoots), envResolver{}}
	session := newResolveSession(builtins)
	if err := session.resolveMap(ctx, raw, ""); err != nil {
		return nil, nil, err
	}

	if !cfg.disableEnv {
		if err := applyBootEnvOverrides(raw, cfg); err != nil {
			return nil, nil, err
		}
	}
	return raw, session.taintedValues, nil
}

func applyBootEnvOverrides(raw map[string]any, cfg loaderConfig) error {
	// 仅对 boot.yaml 中已存在的键执行标准环境变量覆写（不发明额外魔法变量名）
	envTree := collectMatchingLeafEnv(currentEnviron(), raw, cfg.envDelimiter)
	if cfg.envPrefix != "" {
		prefixed := collectPrefixedEnv(currentEnviron(), raw, cfg.envPrefix, cfg.envDelimiter)
		for topKey, val := range prefixed {
			// 只允许覆写 boot.yaml 中已声明的顶层插件区块，避免业务 APP_* 变量误注入 boot 树
			if _, exists := raw[topKey]; exists {
				envTree[topKey] = val
			}
		}
	}
	if len(envTree) == 0 {
		return nil
	}

	merged := koanf.New(defaultDelim)
	if err := merged.Load(confmap.Provider(raw, ""), nil); err != nil {
		return fmt.Errorf("%w: reload boot map: %w", ErrMergeFailed, err)
	}
	if err := merged.Load(confmap.Provider(envTree, ""), nil); err != nil {
		return fmt.Errorf("%w: merge boot env overrides: %w", ErrMergeFailed, err)
	}
	clear(raw)
	maps.Copy(raw, merged.Raw())
	return nil
}

func extractBootSection(name string, rawVal any) (section map[string]any, active bool, err error) {
	if rawVal == nil {
		return nil, false, nil
	}
	m, ok := rawVal.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("%w: boot section %q must be a mapping", ErrUnmarshalFailed, name)
	}
	if len(m) == 0 {
		return nil, false, nil
	}

	section = maps.Clone(m)
	if enabledVal, hasEnabled := section["enabled"]; hasEnabled {
		enabled, isBool := parseBootEnabled(enabledVal)
		if !isBool {
			return nil, false, fmt.Errorf("%w: boot section %q field enabled must be bool", ErrUnmarshalFailed, name)
		}
		if !enabled {
			return nil, false, nil
		}
		delete(section, "enabled")
	}
	return section, true, nil
}

func parseBootEnabled(val any) (enabled, valid bool) {
	switch v := val.(type) {
	case bool:
		return v, true
	case string:
		lower := strings.ToLower(strings.TrimSpace(v))
		if lower == "true" {
			return true, true
		}
		if lower == "false" {
			return false, true
		}
	}
	return false, false
}

func instantiateBootSection(ctx context.Context, name string, section map[string]any) ([]Provider, Resolver, error) {
	key := strings.ToLower(strings.TrimSpace(name))

	registryMu.RLock()
	pFactory := providerFactories[key]
	rFactory := resolverFactories[key]
	registryMu.RUnlock()

	if pFactory == nil && rFactory == nil {
		return nil, nil, fmt.Errorf("%w: unknown boot section %q (missing blank import for driver?)", ErrProviderNotFound, name)
	}

	var providers []Provider
	if pFactory != nil {
		ps, err := pFactory(ctx, section)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: init provider %q: %w", ErrReadFailed, name, err)
		}
		for _, p := range ps {
			if p != nil {
				providers = append(providers, p)
			}
		}
	}

	var resolver Resolver
	if rFactory != nil {
		r, err := rFactory(ctx, section)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: init resolver %q: %w", ErrResolveFailed, name, err)
		}
		resolver = r
	}

	return providers, resolver, nil
}
