// Package alikms 提供基于阿里云官方 alibabacloud-secretsmanager-client-go-v2 的
// gox/config.ScopedResolver 独立子模块（默认支持 KMS 3.0 AAP ClientKey 认证）。
//
// 支持在占位符中使用 ${kms:<secret-name>[?version=<stage>][#<json-key>]}，
// 支持显式结构体配置（NewResolver）与环境变量自动装配（NewResolverFromEnv / WithEnvBootstrap），
// 并内置相对/绝对 Prefix 路径规则与单次加载 singleflight 去重缓存。
package alikms
