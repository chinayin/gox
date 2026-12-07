package nacos

import "errors"

// nacos 子模块哨兵错误定义。
var (
	// ErrInvalidConfig 配置参数缺失或不合法（如未指定服务地址或 DataID）。
	ErrInvalidConfig = errors.New("gox/config/provider/nacos: invalid config")

	// ErrEmptyContent 远端返回的 Nacos 配置内容为空。
	ErrEmptyContent = errors.New("gox/config/provider/nacos: empty config content")
)
