// Package nacos 提供基于官方 nacos-sdk-go/v2 的 gox/config.Provider 独立子模块。
//
// 同时支持自建开源 Nacos 与阿里云 MSE Nacos，支持单 data_id 与多 data_ids 顺序深合并，
// 可通过显式结构体（NewProvider / NewProviders）或独立 boot.yaml（config.WithBootFile）接入。
package nacos
