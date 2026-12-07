// Package alikms 提供基于阿里云官方 alibabacloud-secretsmanager-client-go-v2 的
// gox/config.ScopedResolver 独立子模块（默认支持 AAP ClientKey 认证）。
//
// 支持独立 boot.yaml 引导装配（config.WithBootFile）或 Go 结构体显式传入（NewResolver），
// 按 RFC 3986 顺序解析 ${kms:<secret-name>[?version=<stage>][#<json-key>]}，
// 并支持按环境/地域前缀（如 dev / uat / prod / aws-us-dev / aws-sg-prod）自动拼接与绝对路径跳过前缀。
package alikms
