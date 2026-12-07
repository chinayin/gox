# gox/config/resolver/alikms

[English](README.md)

基于阿里云官方最新版本 `github.com/aliyun/alibabacloud-secretsmanager-client-go-v2` 的独立 `gox/config.ScopedResolver` 子模块，默认支持 **AAP ClientKey** 认证。

## 覆盖优先级与展开时机

```text
server.yaml  <  Nacos (可选)  <  server.local.yaml  <  ENV
```

- 在完成本地文件与 Nacos 合并后，对配置树中的 `${kms:...}` 执行**单次非递归内存展开**（永不落盘）。
- 单次 `LoadContext` / `Render` 内通过 `NewScope()` + `singleflight` 自动去重：同一凭据被多个字段引用（如 DSN 同时引用 `#AccountName` 和 `#AccountPassword`）只发 **1 次** KMS RPC；加载结束即销毁作用域，避免陈旧缓存。
- 所有经 `${kms:...}` 解析的字段自动标记污染：`RenderRedacted` 强制遮蔽为 `******`，解码或校验报错时自动脱敏，绝不回显明文。

## 使用方式

### 方式一：通过独立 `config/boot.yaml` 装配（推荐）

```go
import (
    "github.com/chinayin/gox/config"
    _ "github.com/chinayin/gox/config/resolver/alikms"
)

loader := config.NewLoader(
    config.WithBootFile("config/boot.yaml"), // 无 boot.yaml 时自动静默跳过
    config.WithStrictKeys(),
)
defer loader.Close()

var cfg AppConfig
if err := loader.LoadContext(ctx, "config/server.yaml", &cfg); err != nil {
    log.Fatal(err)
}
```

`config/boot.yaml` 示例：

```yaml
kms:
  region_id: "cn-beijing"
  endpoint: "kst-example.cryptoservice.kms.aliyuncs.com"
  # ca_file: "/etc/kms/PrivateCA.pem"                  # 可选；留空时按 region_id 使用 SDK 内置 CA
  client_key_file: "/var/run/secrets/kms/clientKey.json"
  client_key_password_file: "/var/run/secrets/kms/pass.txt"
  # client_key_password: "${env:KMS_CLIENT_KEY_PASS}"  # 可选：直接传密码（自动落 0600 临时文件，Close 时清理）
  prefix: "dev"                                        # 可选：dev / uat / prod / aws-us-dev / aws-sg-prod；留空原样查找
```

### 方式二：Go 代码显式构造

```go
res, err := alikms.NewResolver(alikms.Config{
    RegionID:              "cn-beijing",
    Endpoint:              "kst-example.cryptoservice.kms.aliyuncs.com",
    ClientKeyFile:         "/var/run/secrets/kms/clientKey.json",
    ClientKeyPasswordFile: "/var/run/secrets/kms/pass.txt",
    Prefix:                "prod",
})
if err != nil {
    log.Fatal(err)
}
defer res.Close()

loader := config.NewLoader(config.WithResolver(res), config.WithStrictKeys())
```

## 占位符语法与前缀规则

支持整值替换及 DSN 字符串内嵌拼接（严格按 RFC 3986 顺序 `<name>[?version=<stage>][#<json-key>]` 解析）：

```yaml
database:
  # prefix=prod -> 实际查找 prod/db/core/order_rw（单次加载仅 1 次 RPC）
  dsn: "mysql://${kms:db/core/order_rw#AccountName}:${kms:db/core/order_rw#AccountPassword}@rm-bp1.mysql.rds.aliyuncs.com:3306/order_db"
ai:
  # 前导 "/" 视为绝对路径，跳过 prefix（跨环境共享凭据）
  ocr_key: "${kms:/shared/ai/ocr#api_key}"
```

- `prefix` 留空：完全按录入名称原样查找。
- 路径穿越段（`..`）直接拒绝。
- JSON 标量提取使用 `json.Decoder.UseNumber()`，防止 64 位整数精度丢失。
