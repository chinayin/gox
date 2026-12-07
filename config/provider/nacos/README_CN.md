# gox/config/provider/nacos

[English](README.md)

基于官方 `github.com/nacos-group/nacos-sdk-go/v2` 的独立 `gox/config.Provider` 子模块，同时支持**自建开源 Nacos** 与**阿里云 MSE Nacos**，纯内存深合并，绝不覆写磁盘上的业务配置文件。

## 覆盖优先级（低 -> 高）

```text
仓库基础配置 (server.yaml)
  < 远端环境配置 (Nacos data_id / data_ids，按声明顺序在内存深合并)
    < 本机调试覆写 (server.local.yaml，不提交 Git，优先级高于 Nacos)
      < 环境变量 (ENV)
```

> 原则：**越靠近运行实例，优先级越高**。`server.yaml` 放公共默认值，Nacos 只需写该环境的差异项；本机联调改 `server.local.yaml` 可临时盖过远端 Nacos，不会影响共享环境。

## 使用方式

### 方式一：通过独立 `config/boot.yaml` 装配（推荐）

```go
import (
    "github.com/chinayin/gox/config"
    _ "github.com/chinayin/gox/config/provider/nacos"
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

`config/boot.yaml` 示例（支持单 `data_id` 或多 `data_ids` 共享同一底层连接按序叠加）：

```yaml
nacos:
  addrs: ["mse-example.nacos.aliyuncs.com:8848"]
  # endpoint: "mse-example.nacos.aliyuncs.com" # 或使用阿里云 MSE Endpoint + region_id
  # region_id: "cn-beijing"
  namespace: "go-dev"
  group: "DEFAULT_GROUP"
  data_ids: ["common.yaml", "order-svc.yaml"]  # 按顺序覆盖，后缀 .json 自动按 JSON 解析
  # 自建 Nacos 鉴权（推荐用 ${env:...} 避免明文进 Git）：
  # username: "${env:NACOS_USERNAME}"
  # password: "${env:NACOS_PASSWORD}"
  # 阿里云 MSE 鉴权：
  # access_key: "${env:MSE_ACCESS_KEY}"
  # secret_key: "${env:MSE_SECRET_KEY}"
  # ram_role_name: "your-ecs-ram-role"
  # 容灾快照策略（默认 false 推荐用于 K8s Fail-Fast；ECS 离线容灾可设为 true）：
  # allow_snapshot_fallback: false
  # cache_dir: "/tmp/gox-nacos-cache"
  # log_dir: "/tmp/gox-nacos-log"
```

### 方式二：Go 代码显式构造

```go
// 单 DataID 用 NewProvider；多 DataIDs 用 NewProviders（共享单一连接）
p, err := nacos.NewProvider(nacos.Config{
    Addrs:     []string{"127.0.0.1:8848"},
    Namespace: "prod-ns",
    Group:     "DEFAULT_GROUP",
    DataID:    "order-svc.yaml",
    Username:  "app-reader",
    Password:  os.Getenv("NACOS_PASSWORD"),
})
if err != nil {
    log.Fatal(err)
}
defer p.Close()

loader := config.NewLoader(config.WithProvider(p), config.WithStrictKeys())
```

## 容灾快照策略（`AllowSnapshotFallback`）

服务**已经启动后**，配置常驻内存结构体，即便 Nacos 不可达也完全不影响运行中进程。`allow_snapshot_fallback` 仅控制**启动拉取那一刻 Nacos 不可达时的行为**：

- **`false`（默认，K8s 推荐）**：设置 `NotLoadCacheAtStart=true` 与 `DisableUseSnapShot=true`，拉取失败立即 Fail-Fast，防止新 Pod 读到陈旧本地快照并进入流量（由 K8s 保留旧 Pod 继续服务）。
- **`true`（传统 ECS / 弱网容灾可选）**：允许 Nacos SDK 回退读取 `cache_dir` 下上次成功拉取的磁盘快照，保障极端断网下仍可拉起进程。

## 部署架构选型：进程外落盘 vs 应用内 SDK 拉取

`gox/config` 天然兼容两种主流模式，团队可按场景自由选择：

1. **模式 1：进程外拉取落盘 -> 应用只读本地文件（推荐用于多语言 Node.js / Python / 轻量无 SDK 依赖服务）**
   - 在 CI / 发布脚本 / K8s InitContainer 里从 Nacos 拉取配置文件到本地（不含明文密码，敏感项仍写 `${kms:...}` 占位符）；
   - Go 服务直接用 `gox/config` 读本地 `server.yaml`，完全无需引入本子模块。
2. **模式 2：应用内 SDK 内存拉取（本模块，推荐用于纯 Go 全环境一致体验）**
   - 本机 `go run`、Docker Compose、K8s 一套代码跑通，纯内存深合并，不依赖外部拉取脚本或容器写权限；
   - 后续按需平滑扩展运行期 `ListenConfig` 动态开关热更。
