// Package config 提供基于 koanf/v2 的无状态、分层、可插拔配置加载能力。
//
// 核心特性：
//   - 单一信源：支持基准文件（config/server.yaml）或 //go:embed 默认 YAML（WithDefaultYAML）
//   - 无状态并发安全：Loader 创建后不可变，支持并发 LoadContext / Render / RenderRedacted
//   - 严格类型安全：ZeroFields=true、WeaklyTypedInput=false、WithStrictKeys() 防拼错键
//   - 统一占位符：支持 ${<scheme>:<target>} 整值替换与 DSN 内嵌拼接、$$ 转义、单次非递归防注入
//   - 内置安全解析器：secretfile（基于 Go 1.26 os.Root 白名单沙箱）与 env
//   - 插件化远端源与密钥解析：通过独立子模块按需接入 config/provider/nacos 与 config/resolver/alikms
package config
