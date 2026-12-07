package alikms

import "errors"

// alikms 子模块哨兵错误定义。
var (
	// ErrInvalidConfig KMS 连接配置缺失或不合法。
	ErrInvalidConfig = errors.New("gox/config/resolver/alikms: invalid config")

	// ErrInvalidTarget 占位符 target 语法非法（如空名称、非法路径穿越 .. 或非法查询参数）。
	ErrInvalidTarget = errors.New("gox/config/resolver/alikms: invalid secret target")

	// ErrSecretKeyNotFound JSON 凭据中未找到 #json-key 指定的字段或该字段非标量值。
	ErrSecretKeyNotFound = errors.New("gox/config/resolver/alikms: secret json key not found")
)
