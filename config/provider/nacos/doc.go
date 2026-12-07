// Package nacos 提供基于官方 nacos-sdk-go/v2 的 gox/config.Provider 独立子模块。
//
// 同时支持自建开源 Nacos（none / basic 鉴权）与阿里云 MSE Nacos（AccessKey/SecretKey 或 RAM 角色），
// 支持显式结构体配置（NewProvider）与环境变量自动装配（NewProviderFromEnv / WithEnvBootstrap）。
package nacos
