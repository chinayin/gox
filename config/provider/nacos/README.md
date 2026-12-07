# gox/config/provider/nacos

[中文文档](README_CN.md)

Independent `gox/config.Provider` sub-module wrapping the official `github.com/nacos-group/nacos-sdk-go/v2`, supporting both **self-hosted open-source Nacos** and **Alibaba Cloud MSE Nacos** via pure in-memory deep merge (never overwrites local config files on disk).

## Priority Model (Low -> High)

```text
server.yaml (repo defaults)
  < Nacos (data_id / data_ids deep-merged in memory in declared order)
    < server.local.yaml (local dev override, git-ignored, overrides Nacos)
      < ENV (runtime override)
```

> Rule: **Closer to the running instance = higher priority.**

## Usage

### 1. Optional `config/boot.yaml` (Recommended)

```go
import (
    "github.com/chinayin/gox/config"
    _ "github.com/chinayin/gox/config/provider/nacos"
)

loader := config.NewLoader(
    config.WithBootFile("config/boot.yaml"), // skipped silently if absent
    config.WithStrictKeys(),
)
defer loader.Close()

var cfg AppConfig
if err := loader.LoadContext(ctx, "config/server.yaml", &cfg); err != nil {
    log.Fatal(err)
}
```

Example `config/boot.yaml` (supports single `data_id` or ordered `data_ids` sharing one underlying Nacos client):

```yaml
nacos:
  addrs: ["mse-example.nacos.aliyuncs.com:8848"]
  # endpoint: "mse-example.nacos.aliyuncs.com" # or MSE Endpoint + region_id
  # region_id: "cn-beijing"
  namespace: "go-dev"
  group: "DEFAULT_GROUP"
  data_ids: ["common.yaml", "order-svc.yaml"]  # merged in order; .json auto-detected
  # Self-hosted Nacos auth (use ${env:...} to keep secrets out of Git):
  # username: "${env:NACOS_USERNAME}"
  # password: "${env:NACOS_PASSWORD}"
  # Alibaba Cloud MSE auth:
  # access_key: "${env:MSE_ACCESS_KEY}"
  # secret_key: "${env:MSE_SECRET_KEY}"
  # ram_role_name: "your-ecs-ram-role"
  # Snapshot fallback policy (default false for K8s Fail-Fast; set true for ECS offline resilience):
  # allow_snapshot_fallback: false
  # cache_dir: "/tmp/gox-nacos-cache"
  # log_dir: "/tmp/gox-nacos-log"
```

### 2. Explicit Go Struct

```go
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

## Snapshot Fallback (`AllowSnapshotFallback`)

Once a service has started, config lives in Go memory and is unaffected if Nacos later becomes unreachable. `allow_snapshot_fallback` controls behavior **at startup fetch time when Nacos is unreachable**:

- **`false` (default, recommended for K8s)**: Sets `NotLoadCacheAtStart=true` and `DisableUseSnapShot=true` so startup fails fast instead of silently serving stale disk snapshots.
- **`true` (optional for ECS / offline resilience)**: Allows Nacos SDK to fall back to the last cached snapshot under `cache_dir`.

## Deployment Patterns: External Pull vs In-App SDK

`gox/config` natively supports both patterns:

1. **External pull to local file (recommended for polyglot Node.js / Python or zero-SDK services)**: Pull config in CI / entrypoint / InitContainer (keeping secrets as `${kms:...}` placeholders), and read the local file with `gox/config` without importing this sub-module.
2. **In-app SDK memory pull (this module, recommended for Go consistency)**: Same Go code works across local `go run`, Docker Compose, and K8s with pure in-memory merging and a smooth future path to runtime `ListenConfig` hot updates.
