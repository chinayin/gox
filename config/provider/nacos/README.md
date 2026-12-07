# gox/config/provider/nacos

`gox/config` 的独立 Nacos 配置提供者子模块（独立 `go.mod`，不污染 `gox` 根模块依赖），基于官方 `nacos-sdk-go/v2` 做薄层封装，同时支持 **自建开源 Nacos** 与 **阿里云 MSE Nacos**。

## 特性

- **强制 Fail-Fast**：默认开启 `NotLoadCacheAtStart: true` 与 `DisableUseSnapShot: true`，远端不可达时绝不静默回退旧快照。
- **双模式鉴权**：支持自建 Nacos（无鉴权 / `Username` + `Password`）与阿里云 MSE（`AccessKey` + `SecretKey` 或 `RAMRoleName`）。
- **优雅关闭**：复用单例 Client，暴露带超时保护的 `Close()` 防止断网阻塞。

## 使用示例

```go
prov, err := nacos.NewProvider(nacos.Config{
	Addrs:     []string{"127.0.0.1:8848"},
	Namespace: "prod",
	DataID:    "order-svc.yaml",
	Username:  "mock-user",
	Password:  "mock-password",
})
if err != nil {
	panic(err)
}
defer prov.Close()

loader := config.NewLoader(
	config.WithProvider(prov),
	config.WithStrictKeys(),
)
```

或通过匿名导入配合 `config.WithEnvBootstrap()` 与 `CONFIG_PROVIDERS=nacos` 自动装配：

```go
import (
	"github.com/chinayin/gox/config"
	_ "github.com/chinayin/gox/config/provider/nacos"
)
```
