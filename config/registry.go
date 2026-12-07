package config

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	envConfigProviders = "CONFIG_PROVIDERS"
	envConfigTimeout   = "CONFIG_TIMEOUT"
)

// ProviderFactory 根据环境/配置构造 Provider 实例的工厂函数，供 WithEnvBootstrap() 自动装配使用。
type ProviderFactory func(ctx context.Context) (Provider, error)

// ResolverFactory 根据环境/配置构造 Resolver 实例的工厂函数，供 WithEnvBootstrap() 自动装配使用。
// 若当前环境未启用该解析器（例如未配置 KMS），工厂可返回 (nil, nil) 表示跳过。
type ResolverFactory func(ctx context.Context) (Resolver, error)

var (
	registryMu        sync.RWMutex
	providerFactories = make(map[string]ProviderFactory)
	resolverFactories = make(map[string]ResolverFactory)
)

// RegisterProviderFactory 注册指定名称的 Provider 工厂（由驱动子模块在 init() 中调用）。
func RegisterProviderFactory(name string, factory ProviderFactory) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" || factory == nil {
		return
	}
	registryMu.Lock()
	providerFactories[key] = factory
	registryMu.Unlock()
}

// RegisterResolverFactory 注册指定 scheme 的 Resolver 工厂（由驱动子模块在 init() 中调用）。
func RegisterResolverFactory(scheme string, factory ResolverFactory) {
	key := strings.ToLower(strings.TrimSpace(scheme))
	if key == "" || factory == nil {
		return
	}
	registryMu.Lock()
	resolverFactories[key] = factory
	registryMu.Unlock()
}

func buildBootstrapProviders(ctx context.Context) ([]Provider, error) {
	raw := strings.TrimSpace(os.Getenv(envConfigProviders))
	if raw == "" {
		return nil, nil
	}

	parts := strings.Split(raw, ",")
	providers := make([]Provider, 0, len(parts))

	registryMu.RLock()
	defer registryMu.RUnlock()

	for _, p := range parts {
		name := strings.ToLower(strings.TrimSpace(p))
		if name == "" || name == "file" {
			continue
		}
		factory, ok := providerFactories[name]
		if !ok {
			return nil, fmt.Errorf("%w: %q", ErrProviderNotFound, name)
		}
		prov, err := factory(ctx)
		if err != nil {
			return nil, fmt.Errorf("%w: init provider %q: %w", ErrReadFailed, name, err)
		}
		if prov != nil {
			providers = append(providers, prov)
		}
	}
	return providers, nil
}

func buildBootstrapResolvers(ctx context.Context) ([]Resolver, error) {
	registryMu.RLock()
	factories := make(map[string]ResolverFactory, len(resolverFactories))
	for k, v := range resolverFactories {
		factories[k] = v
	}
	registryMu.RUnlock()

	resolvers := make([]Resolver, 0, len(factories))
	for scheme, factory := range factories {
		r, err := factory(ctx)
		if err != nil {
			return nil, fmt.Errorf("%w: init resolver %q: %w", ErrResolveFailed, scheme, err)
		}
		if r != nil {
			resolvers = append(resolvers, r)
		}
	}
	return resolvers, nil
}

func resolveBootstrapTimeout(defaultDur time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(envConfigTimeout))
	if raw == "" {
		return defaultDur
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	return defaultDur
}
