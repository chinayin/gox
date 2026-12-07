# gox/config/resolver/alikms

`gox/config` 的独立阿里云 KMS 凭据管家解析子模块（独立 `go.mod`，不污染 `gox` 根模块依赖），基于阿里云最新官方 **`alibabacloud-secretsmanager-client-go-v2`** 做薄层封装，默认支持 **KMS 3.0 AAP `ClientKey`** 认证。

## 特性

- **统一占位符**：支持 `${kms:<secret-name>[?version=<stage>][#<json-key>]}`，支持整值替换与 DSN 内嵌拼接。
- **相对 / 绝对 `Prefix` 规则**：支持 `dev`/`uat`/`prod`/`aws-us-dev`/`aws-sg-prod` 等前缀（留空原样查找）；`/` 开头绝对路径（如 `${kms:/shared/ai/ocr#api_key}`）自动跳过前缀。
- **单次加载去重缓存**：实现 `config.ScopedResolver` + `singleflight`，同一条 DSN 引用 `#AccountName` 与 `#AccountPassword` 仅触发 1 次 KMS RPC，加载结束即释放，不留陈旧缓存。
- **安全加固**：JSON 提取强制 `UseNumber()` 防大整数失真；捕获 `*tea.SDKError` 时只保留 `Code`/`StatusCode`，不透传响应明文。

## 使用示例

```go
kmsResolver, err := alikms.NewResolver(alikms.Config{
	RegionID:              "cn-hangzhou",
	Endpoint:              "kst-xxx.cryptoservice.kms.aliyuncs.com",
	ClientKeyFile:         "/etc/kms/clientKey.json",
	ClientKeyPasswordFile: "/etc/kms/clientKey.pass",
	Prefix:                "prod", // 留空则原样查找
})
if err != nil {
	panic(err)
}
defer kmsResolver.Close()

loader := config.NewLoader(
	config.WithResolver(kmsResolver),
	config.WithStrictKeys(),
)
```

或匿名导入配合 `config.WithEnvBootstrap()` 与 `CONFIG_KMS_*` 环境变量自动装配：

```go
import (
	"github.com/chinayin/gox/config"
	_ "github.com/chinayin/gox/config/resolver/alikms"
)
```
