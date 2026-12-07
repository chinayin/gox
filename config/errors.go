package config

import "errors"

// config 包哨兵错误定义，统一使用 "gox/config: " 前缀。
var (
	// ErrNotFound 目录中未找到任何配置文件。
	ErrNotFound = errors.New("gox/config: not found")

	// ErrReadFailed 读取本地配置文件或拉取远端 Provider 失败。
	ErrReadFailed = errors.New("gox/config: read failed")

	// ErrMergeFailed 解析或合并配置层失败（如 YAML/JSON 语法错误）。
	ErrMergeFailed = errors.New("gox/config: merge failed")

	// ErrResolveFailed 解析 ${<scheme>:<target>} 引用失败。
	ErrResolveFailed = errors.New("gox/config: resolve reference failed")

	// ErrUnmarshalFailed 反序列化到目标结构体失败（含严格模式下发现未知键）。
	ErrUnmarshalFailed = errors.New("gox/config: unmarshal failed")

	// ErrValidationFailed 业务 Validate() 校验失败。
	ErrValidationFailed = errors.New("gox/config: validation failed")

	// ErrInvalidTarget 传入的 target 不是非空结构体指针。
	ErrInvalidTarget = errors.New("gox/config: target must be a non-nil pointer to struct")

	// ErrProviderNotFound boot.yaml 引导区块指定的 Provider 未注册。
	ErrProviderNotFound = errors.New("gox/config: provider not registered")

	// ErrResolverNotFound 引用占位符对应的 Resolver 未注册。
	ErrResolverNotFound = errors.New("gox/config: resolver not registered")
)
