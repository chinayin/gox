package config

import (
	"slices"
	"strings"
	"time"
)

const (
	defaultTagName   = "mapstructure"
	defaultEnvDelim  = "_"
	defaultTimeout   = 10 * time.Second
	defaultDelim     = "."
	maskedRedaction  = "******"
	maxSecretFileLen = 1 << 20 // 1 MiB，防止读取超大文件或设备导致 OOM
)

// defaultFileResolverRoots 内置 secretfile 解析器默认允许的根目录白名单。
var defaultFileResolverRoots = []string{"/run/secrets", "/etc/secrets"}

// Option 配置加载器选项。
type Option func(*loaderConfig)

type loaderConfig struct {
	defaultYAML      []byte
	optionalFile     bool
	overlayFiles     []string
	disableLocalFile bool

	disableEnv   bool
	envPrefix    string
	envDelimiter string

	strictKeys bool
	tagName    string

	providers         []Provider
	resolvers         []Resolver
	fileResolverRoots []string
	allowEnvRef       bool
	bootFile          string
	timeout           time.Duration
}

func defaultLoaderConfig() loaderConfig {
	return loaderConfig{
		envDelimiter:      defaultEnvDelim,
		tagName:           defaultTagName,
		fileResolverRoots: slices.Clone(defaultFileResolverRoots),
		timeout:           defaultTimeout,
	}
}

// WithDefaultYAML 注册最低优先级的内嵌默认 YAML 字节（配合 //go:embed defaults.yaml 使用）。
func WithDefaultYAML(data []byte) Option {
	return func(c *loaderConfig) {
		if len(data) > 0 {
			c.defaultYAML = slices.Clone(data)
		}
	}
}

// WithOptionalFile 允许主配置文件 path 为空或文件不存在时跳过，不返回 ErrReadFailed。
// 常与 WithDefaultYAML 或远端 Provider 配合使用。
func WithOptionalFile() Option {
	return func(c *loaderConfig) {
		c.optionalFile = true
	}
}

// WithOverlayFiles 指定位于主配置文件之后、远端 Provider 与 .local.yaml 之前的多环境覆盖文件。
func WithOverlayFiles(paths ...string) Option {
	return func(c *loaderConfig) {
		for _, p := range paths {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				c.overlayFiles = append(c.overlayFiles, trimmed)
			}
		}
	}
}

// WithoutLocalFile 禁用自动加载同目录 <name>.local.yaml 覆盖文件。
func WithoutLocalFile() Option {
	return func(c *loaderConfig) {
		c.disableLocalFile = true
	}
}

// WithoutEnv 禁用环境变量覆盖。
func WithoutEnv() Option {
	return func(c *loaderConfig) {
		c.disableEnv = true
	}
}

// WithEnvPrefix 设置环境变量前缀（如 "APP" -> 读取 APP_ 或 APP__ 开头的变量并剥离前缀）。
func WithEnvPrefix(prefix string) Option {
	return func(c *loaderConfig) {
		c.envPrefix = strings.TrimSpace(prefix)
	}
}

// WithEnvDelimiter 设置环境变量层级分隔符。
// 默认 "_" 兼容旧部署（SERVER_PORT -> server.port）；
// 推荐设为 "__" 以完整支持 snake_case 字段名（APP__DATABASE__MAX_IDLE_CONNS -> database.max_idle_conns）。
func WithEnvDelimiter(sep string) Option {
	return func(c *loaderConfig) {
		if sep != "" {
			c.envDelimiter = sep
		}
	}
}

// WithStrictKeys 启用严格键校验（mapstructure ErrorUnused: true）。
// 配置文件或带前缀的环境变量中出现目标结构体未定义的键时立即返回 ErrUnmarshalFailed。
func WithStrictKeys() Option {
	return func(c *loaderConfig) {
		c.strictKeys = true
	}
}

// WithTagName 指定反序列化读取的 struct tag，默认 "mapstructure"。
func WithTagName(tag string) Option {
	return func(c *loaderConfig) {
		if trimmed := strings.TrimSpace(tag); trimmed != "" {
			c.tagName = trimmed
		}
	}
}

// WithProvider 显式注入一个或多个覆盖层配置提供者（按传入顺序从低到高合并）。
func WithProvider(providers ...Provider) Option {
	return func(c *loaderConfig) {
		for _, p := range providers {
			if p != nil {
				c.providers = append(c.providers, p)
			}
		}
	}
}

// WithResolver 显式注入或覆盖指定 scheme 的引用解析器。
func WithResolver(resolvers ...Resolver) Option {
	return func(c *loaderConfig) {
		for _, r := range resolvers {
			if r != nil {
				c.resolvers = append(c.resolvers, r)
			}
		}
	}
}

// WithFileResolverRoots 为内置 secretfile 解析器设置允许读取的根目录白名单（基于 Go 1.26 os.Root）。
// 默认白名单为 ["/run/secrets", "/etc/secrets"]。
func WithFileResolverRoots(dirs ...string) Option {
	return func(c *loaderConfig) {
		roots := make([]string, 0, len(dirs))
		for _, d := range dirs {
			if trimmed := strings.TrimSpace(d); trimmed != "" {
				roots = append(roots, trimmed)
			}
		}
		c.fileResolverRoots = roots
	}
}

// WithAllowEnvRef 控制环境变量覆写的值是否允许触发 ${<scheme>:<target>} 引用展开，默认 false。
func WithAllowEnvRef(allow bool) Option {
	return func(c *loaderConfig) {
		c.allowEnvRef = allow
	}
}

// WithBootFile 指定可选的独立基础设施引导文件（如 "config/boot.yaml"），用于声明 Nacos / KMS 等插件配置。
//   - 若文件不存在则静默跳过，项目退化为纯本地配置加载；
//   - 若文件存在，则按同名规则自动合并 <name>.local.<ext>（除非启用 WithoutLocalFile），
//     并支持内置 ${env:...} / ${secretfile:...} 占位符、enabled: false 开关与标准环境变量覆写；
//   - 使用完毕后请调用 Loader.Close() 释放引导创建的远端客户端与临时文件。
func WithBootFile(path string) Option {
	return func(c *loaderConfig) {
		c.bootFile = strings.TrimSpace(path)
	}
}

// WithTimeout 设置单次 LoadContext / Render 拉取远端 Provider 与解析 Resolver 的总超时，默认 10s。
func WithTimeout(d time.Duration) Option {
	return func(c *loaderConfig) {
		if d > 0 {
			c.timeout = d
		}
	}
}
