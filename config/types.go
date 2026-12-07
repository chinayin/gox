package config

import "context"

// Format 标识配置源载荷格式，默认 FormatYAML。
type Format string

const (
	// FormatYAML YAML 配置格式。
	FormatYAML Format = "yaml"
	// FormatJSON JSON 配置格式。
	FormatJSON Format = "json"
)

// Provider 定义可插拔的配置提供者（远端配置中心、内存字节、自定义存储等）。
type Provider interface {
	// Name 返回提供者名称（用于日志与错误上下文，如 "nacos:prod/server.yaml"）。
	Name() string
	// Format 返回载荷格式（留空默认 FormatYAML）。
	Format() Format
	// Load 拉取配置原始字节；实现必须遵守 ctx 超时与取消。
	Load(ctx context.Context) ([]byte, error)
}

// Resolver 定义可插拔的占位符引用解析器，对应语法 ${<scheme>:<target>}。
type Resolver interface {
	// Scheme 返回处理的协议名（小写字母/数字/连字符），如 "kms"、"kms-cipher"、"secretfile"、"env"。
	Scheme() string
	// Resolve 根据原始 target 解析真实值；严禁在 error 中回显已解密的明文密钥。
	Resolve(ctx context.Context, target string) (string, error)
}

// ScopedResolver 为可选扩展接口：适用于长期复用底层客户端（如 KMS Client / STS 凭据），
// 但需要将结果缓存严格限定在“单次 LoadContext / Render 生命周期内”的解析器。
// 每次加载调用 NewScope() 创建临时作用域（内部可做 singleflight 去重），加载结束即随作用域被回收。
type ScopedResolver interface {
	Resolver
	NewScope() Resolver
}

// Validatable 配置反序列化完成后自动执行的业务强校验接口（建议结合 gox/validator）。
type Validatable interface {
	Validate() error
}
