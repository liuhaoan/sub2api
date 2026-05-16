# 翻墙代理（Upstream Proxy Chain）设计

- **Date**: 2026-05-15
- **Owner**: Karin (12805)
- **Status**: Draft — pending implementation plan
- **触发页面**: `/admin/proxies`

## 1. 背景与目标

部分账号配置的"出口代理"（`Account.proxy_id` → `Proxy` 表）所在 IP/线路从国内不可直连，但可以从一个"翻墙代理"出去后再连到。当前没有任何机制能让一个出口代理走另一个代理做跳板，所以一旦出口代理在墙外的某个不可直连段，整个账号就废了。

### 目标
- 在 `/admin/proxies` 顶部新增一个**单条全局翻墙代理**配置。
- 每个出口代理（`Proxy` 行）自带一个 `via_chain` 布尔字段，标记"是否经翻墙代理跳板"。
- 启用全局翻墙代理后，**仅 `via_chain=true` 的出口代理**的账号请求自动变成：本机 → 翻墙代理 → 出口代理 → 上游。
- `via_chain=false` 或全局未启用 → 出口代理继续直连，行为与现在完全一致。
- 未配出口代理的账号继续直连，不受影响。
- 业务层（Gateway / OAuth / WebSearch / Antigravity / Vertex / 账号探活 / 账号用量同步）**只在调用 `httpUpstream` 时多传一个 `viaChain bool`**，其它逻辑不动。

### Non-goals
- 多条翻墙代理同时启用 / 负载均衡 / 健康检查切换。当前阶段单条全局即可。
- 每个出口代理单独绑定一个父代理（仍是"全局唯一父代理 + 每代理是否参与"二档制）。
- 把翻墙代理也加进现有 proxy 表做 CRUD。

## 2. 需求确认（来自 brainstorming）

| 问题 | 决定 |
|---|---|
| 适用范围 | 仅作用于已配出口代理的账号，未配代理的账号保持直连 |
| 数量 | 单个全局翻墙代理 |
| 全局配置存储 | settings 键值表；UI 在 `/admin/proxies` 顶部加面板 |
| 每代理粒度 | 出口代理表加 `via_chain` 布尔字段；标准添加 / 快捷添加 / 编辑三个表单都有这个开关 |
| 新代理默认 | 取当前全局翻墙代理 enabled 状态：开 → 默认走，关 → 默认不走 |
| 老代理（迁移时）默认 | 全部置为 `true`（默认走翻墙），与原"全局开了就一刀切"语义对齐；全局未启用时此默认不可见 |

## 3. 数据模型

新增 6 个 setting key（写入 `settings` 表，归属 namespace `proxy.chain.*`）：

| key | 值 | 默认 | 校验 |
|---|---|---|---|
| `proxy.chain.enabled` | `"true"` / `"false"` | `"false"` | bool |
| `proxy.chain.protocol` | `http` / `https` / `socks5` / `socks5h` | `""` | enum，启用时必填 |
| `proxy.chain.host` | 字符串 | `""` | 非空，启用时必填；走 `urlvalidator.ValidateResolvedIP`（与现有出口代理校验一致） |
| `proxy.chain.port` | 1-65535 | `""` | 启用时必填 |
| `proxy.chain.username` | 字符串 | `""` | 选填 |
| `proxy.chain.password` | 字符串 | `""` | 选填。明文落 settings 表（与现有 `smtp_password` / `Proxy.Password` 同等处理）；GET 永不回显，只回 `has_password` 布尔 |

### 一致性约束
- 写入时如果 `enabled=true` 但 protocol/host/port 任一为空 → 422，不写入。
- 已存在 enabled=true 的配置，PUT 时把 protocol/host/port 改空 → 拒绝；要么先 `enabled=false`，要么同时给齐字段。
- protocol 与 `proxyutil` 已支持的 4 种 scheme 一致；新增 scheme 需要同步扩 `ChainDialer`。

### 出口代理表新增字段

`backend/ent/schema/proxy.go` 增加：

```go
field.Bool("via_chain").
    Default(true).
    Comment("当全局翻墙代理启用时，此出口代理是否经翻墙跳板；为 false 则始终直连出口"),
```

对应：
- `go generate ./ent` 重新生成
- 新 migration 文件 `backend/migrations/NNN_proxies_add_via_chain.sql`：
  ```sql
  ALTER TABLE proxies
      ADD COLUMN via_chain BOOLEAN NOT NULL DEFAULT TRUE;
  ```
  老数据自动得到 `true`，与"老代理默认走翻墙"约定一致。
- `service.Proxy` 模型加 `ViaChain bool` 字段
- `service.CreateProxyInput` / `UpdateProxyInput` 加 `ViaChain *bool`（指针：nil 表示不改 / 用默认）

> **bool 零值陷阱（Task 1 实施时发现）**：repo 层 `Create` 无条件 `SetViaChain(proxy.ViaChain)`，Ent 的 `Default(true)` 仅在字段未被 Set 时生效——所以 repo 层做不到"未传时默认 true"语义。这是为什么上面 input 用 `*bool` 而非 `bool`：service 层负责把 nil 翻译成默认值（默认值由 Task 9 admin_service 取当前全局 chain enabled 兜底），repo 层只做忠实 round-trip。"老数据默认 true" 由 migration 的 `NOT NULL DEFAULT TRUE` 在 DB 层保证，不依赖 Go 代码。

### "实际是否链式"的判定
对一次出口请求 `(globalChainEnabled, exitProxy.ViaChain)` 二元组的语义：

| globalChainEnabled | exitProxy.ViaChain | 结果 |
|---|---|---|
| false | * | 直连出口（无链式） |
| true | true | 链式（本机 → 翻墙 → 出口 → 上游） |
| true | false | 直连出口（与"全局没开"行为一致） |
| true | true 但全局配置不完整 | 视为 false 安全降级 + 写一行 ops warning，不阻塞请求 |

### 进程内缓存
仿照现有 `gatewayForwardingCache` / `backendModeCache`：
- `chainProxyCache atomic.Value` 持有 `*cachedChainProxy`
- TTL 60s，错误 TTL 5s，DB 查询超时 5s
- `singleflight.Group` 防 thundering herd
- `Setting Service` 在 `SetMultiple` 触及任何一个 `proxy.chain.*` key 时，调 `invalidateChainProxyCache()` 使下次读取走 DB

`cachedChainProxy` 结构：
```go
type cachedChainProxy struct {
    enabled  bool
    parsed   *url.URL // 已合成完整 URL；enabled=false 或不完整时为 nil
    fpHash   string   // 用于 transport 缓存键去重，下游切换时强制失效
    expiresAt int64
}
```

## 4. Dialer 设计

### 4.1 `proxyutil.ChainDialer`

新建 `backend/internal/pkg/proxyutil/chain_dialer.go`：

```go
// ChainDialer 返回一个 ContextDialer：先连 parent，再以 parent 的连接为
// "出口"去连 exit；最终 transport 用这个 dialer 拨到目标 host:port。
//
// parent 必须是 http/https/socks5/socks5h 之一。
// exit 必须是 http/https/socks5/socks5h 之一。
// parent==nil 时退化为单跳（等同于现有 ConfigureTransportProxy 的 dialer 部分）。
func ChainDialer(parent, exit *url.URL) (proxy.ContextDialer, error)
```

四类组合实现：

| parent → exit | 实现 |
|---|---|
| socks5 → socks5 | `proxy.FromURL(exit, proxy.FromURL(parent, proxy.Direct))` |
| socks5 → http | parent 给一个 SOCKS5 dialer，自定义 `httpConnectDialer{parentDialer, exit}`：先 SOCKS5 dial 到 `exit.host:exit.port`，在那条 conn 上发 `CONNECT target HTTP/1.1` |
| http → socks5 | 自定义 `httpConnectDialer{net.Dialer, parent}`，dial parent 后 CONNECT 到 `exit.host:exit.port` 拿一条到 exit 的隧道；再用 SOCKS5 协议在这条隧道上发起 SOCKS5 handshake 拨到 target |
| http → http | parent CONNECT 到 exit；exit 上再 CONNECT 到 target（两层 CONNECT） |

`https` 视为 `http` + TLS 包裹；进入 parent 之前先用 `tls.Client` 包装。

### 4.2 与现有 `ConfigureTransportProxy` 的关系

`ConfigureTransportProxy(transport, exit)` 当前的语义是：把 exit 配为 transport 的代理。**保留它的当前行为不动**，新增 `ConfigureTransportProxyChain(transport, parent, exit)`：

```go
func ConfigureTransportProxyChain(transport *http.Transport, parent, exit *url.URL) error {
    if parent == nil {
        return ConfigureTransportProxy(transport, exit) // 兼容老路径
    }
    if exit == nil {
        // 没有 exit 就只走 parent；按 user 决定，未启用此分支
        return ConfigureTransportProxy(transport, parent)
    }
    dialer, err := ChainDialer(parent, exit)
    if err != nil { return err }
    transport.Proxy = nil // 关键：用 DialContext 接管，禁掉 transport 自带的代理路径
    transport.DialContext = dialer.DialContext
    return nil
}
```

### 4.3 与 TLS 指纹 dialer 的整合

现有 `tlsfingerprint.NewHTTPProxyDialer(profile, exitURL)` 与 `NewSOCKS5ProxyDialer(profile, exitURL)` 用 `net.Dialer` 直拨 exit。需要让它们接受可选的 `parentDialer proxy.ContextDialer`：

```go
func NewHTTPProxyDialer(profile *Profile, exit *url.URL, opts ...DialerOption) *HTTPProxyDialer
func NewSOCKS5ProxyDialer(profile *Profile, exit *url.URL, opts ...DialerOption) *SOCKS5ProxyDialer

type DialerOption func(*dialerOpts)
func WithParentDialer(d proxy.ContextDialer) DialerOption
```

`buildUpstreamTransportWithTLSFingerprint` 在拿到 chain 配置后：
- exit 是 socks5 → `NewSOCKS5ProxyDialer(profile, exit, WithParentDialer(parentChainDialer))`
- exit 是 http → `NewHTTPProxyDialer(profile, exit, WithParentDialer(parentChainDialer))`
- exit nil → 走原有 `TLSFingerprintDialer` 直连，与 chain 无关

### 4.4 接入点：`http_upstream.go`

`HTTPUpstream` interface（`backend/internal/service/http_upstream.go` 接口定义处）方法签名增加一个 `viaChain bool` 参数：

```go
// 旧
Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error)
DoWithTLS(req, proxyURL, accountID, accountConcurrency, profile) (*http.Response, error)

// 新
Do(req *http.Request, proxyURL string, viaChain bool, accountID int64, accountConcurrency int) (*http.Response, error)
DoWithTLS(req, proxyURL, viaChain, accountID, accountConcurrency, profile) (*http.Response, error)
```

`viaChain` 的含义：**仅在调用方明确希望此请求参与链式时为 true**（出口代理来自一个 `Proxy` 行且 `proxy.ViaChain=true`）。`viaChain=false` 始终直连出口，无论全局配置如何。

`buildUpstreamTransport(...)` / `buildUpstreamTransportWithTLSFingerprint(...)` 内部：
1. `parent := nil`
2. 若 `viaChain` 且 `chainProxyCache.Load().enabled && cache.parsed != nil` → `parent = cache.parsed`
3. 否则 `parent = nil` 走老路径

**调用方迁移**（mechanical pass）：每个 `s.httpUpstream.Do(req, proxyURL, accountID, accountConcurrency)` 改成：

```go
viaChain := account.Proxy != nil && account.Proxy.ViaChain
proxyURL := ""
if account.Proxy != nil { proxyURL = account.Proxy.URL() }
resp, err := s.httpUpstream.Do(req, proxyURL, viaChain, accountID, accountConcurrency)
```

涉及文件（grep 结果）：
- `gateway_service.go`（多处 `account.Proxy.URL()`）
- `gateway_forward_as_responses.go` / `gateway_forward_as_chat_completions.go`
- `gateway_websearch_emulation.go`
- `openai_gateway_*.go`（chat_completions / chat_completions_raw / messages）
- `openai_apikey_responses_probe.go`
- `antigravity_gateway_service.go`
- `gemini_messages_compat_service.go` / `gemini_oauth_service.go` / `gemini_token_provider.go`
- `oauth_service.go` / `antigravity_oauth_service.go`
- `account_test_service.go` / `account_usage_service.go`
- `vertex_service_account.go`
- `admin_service.go`（`TestProxy` / `CheckProxyQuality` 路径）
- `handler/admin/openai_oauth_handler.go`
- `pkg/websearch/manager.go`（接口边界，看是否暴露 viaChain）
- `pkg/antigravity/client.go`

OAuth / 探活类调用通常拿到的是裸 `*service.Proxy`（非账号外键），同样从 `proxy.ViaChain` 推 `viaChain`。

**缓存键调整**：`buildCacheKey(isolation, proxyKey, accountID)` → `buildCacheKey(isolation, proxyKey, chainKey, accountID)`。`chainKey` 规则：
- `viaChain=false` → `""`
- `viaChain=true && global enabled` → `cachedChainProxy.fpHash`
- `viaChain=true && global disabled` → `""`（与实际 dial 路径保持一致）

`shouldReuseEntry` 同步增加 chainKey 对比。chain 配置变更通过 setting 失效回调（`SetOnUpdateCallback`）触发 `chainProxyCache.Store(nil)`，下次读取重建；旧 transport 自然因为 chainKey 不匹配被替换。

## 5. API

### 5.1 路由

`backend/internal/server/routes/admin.go` 在 `/admin/proxies` 子组下加：

| 方法 | 路径 | 行为 |
|---|---|---|
| GET | `/admin/proxies/chain` | 读取当前配置 |
| PUT | `/admin/proxies/chain` | 整体写入（幂等） |
| POST | `/admin/proxies/chain/test` | 用提交的（或当前已存）配置发一次 GET `https://api.ipify.org/?format=json`，超时 10s，返回 latency / 落地 IP |

权限：复用现有 `adminAuth` 中间件。

### 5.2 Handler

新建 `backend/internal/handler/admin/chain_proxy_handler.go`：

```go
type ChainProxyHandler struct {
    settingService service.SettingService
    httpUpstream   service.HTTPUpstream // 用于 test 端点
}

type ChainProxyDTO struct {
    Enabled  bool   `json:"enabled"`
    Protocol string `json:"protocol"`
    Host     string `json:"host"`
    Port     int    `json:"port"`
    Username string `json:"username"`
    HasPassword bool `json:"has_password"` // 出参才有，告诉前端"已存了密码"
}

type ChainProxyUpdateRequest struct {
    Enabled       bool    `json:"enabled"`
    Protocol      string  `json:"protocol" binding:"omitempty,oneof=http https socks5 socks5h"`
    Host          string  `json:"host"`
    Port          int     `json:"port" binding:"omitempty,min=1,max=65535"`
    Username      string  `json:"username"`
    Password      *string `json:"password"`       // nil = 不改；"" = 清空；非空 = 覆盖
    ClearPassword bool    `json:"clear_password"` // 与 Password 二选一，前端可任选；都为零值时不动
}

type ChainProxyTestRequest struct {
    // 全部 omitempty；缺字段时回退到 DB 当前值
    Enabled  *bool   `json:"enabled"`
    Protocol string  `json:"protocol"`
    Host     string  `json:"host"`
    Port     int     `json:"port"`
    Username string  `json:"username"`
    Password *string `json:"password"`
}

type ChainProxyTestResponse struct {
    Success    bool   `json:"success"`
    Message    string `json:"message"`
    LatencyMs  int64  `json:"latency_ms"`
    IPAddress  string `json:"ip_address,omitempty"`
}
```

PUT 写入用 `executeAdminIdempotentJSON("admin.proxies.chain.update", req, ...)` 包装。

### 5.3 Password 三态语义

为避免「省略 = 清空」的踩雷：
- `password: null`（或字段不传）+ `clear_password: false` → **不修改**
- `password: "<非空>"` → **覆盖**
- `password: ""` 或 `clear_password: true` → **清空**

GET 接口永远不返回明文 password，只返回 `has_password` 布尔位。

### 5.4 出口代理 CRUD 增加 `via_chain`

修改 `backend/internal/handler/admin/proxy_handler.go` 内三个请求结构 + `service.{Create,Update}ProxyInput`：

```go
type CreateProxyRequest struct {
    Name     string `json:"name" binding:"required"`
    Protocol string `json:"protocol" binding:"required,oneof=http https socks5 socks5h"`
    Host     string `json:"host" binding:"required"`
    Port     int    `json:"port" binding:"required,min=1,max=65535"`
    Username string `json:"username"`
    Password string `json:"password"`
    ViaChain *bool  `json:"via_chain"` // 新增；nil = 取服务端默认（取当前全局 enabled）
}

type UpdateProxyRequest struct {
    // ... 原字段保留
    ViaChain *bool `json:"via_chain"` // nil = 不改
}

type BatchCreateProxyItem struct {
    // ... 原字段
    ViaChain *bool `json:"via_chain"` // 整批共用一个值，从前端 batch 表单的开关取
}
```

`AdminService.CreateProxy` 行为：
- `ViaChain == nil` → 读 `chainProxyCache` 当前 `enabled` 值作为默认（与"前端默认逻辑"双保险，防止前端漏传）
- `ViaChain != nil` → 用传入值

`BatchCreate` 时 handler 把 `req.Proxies[i].ViaChain` 透传；nil 走同上服务端默认。

GET / List 响应 DTO（`AdminProxy` / `AdminProxyWithAccountCount`）增加 `via_chain bool` 字段，前端表格据此显示徽章。

## 6. UI

### 6.1 组件

新建 `frontend/src/components/admin/proxies/ChainProxyPanel.vue`，挂在 `ProxiesView.vue` 顶部 `<template #filters>` 之上的位置：

```
┌─ 翻墙代理（全局）  [▾收起]            ────┐
│ [开关 ●] socks5 ▾  127.0.0.1 : 7890       │
│ 用户名 ___  密码 ●●●●●● [👁] [✕清空]        │
│                       [测连通]  [保存]    │
│ 仅作用于已配出口代理的账号                 │
│ （上次测试：2026-05-15 17:23 → IP 1.2.3.4）│
└────────────────────────────────────────────┘
```

- 默认展开。本地存折叠状态到 `localStorage('admin.proxies.chain.collapsed')`
- 关闭开关后，编辑区灰显但仍可读
- 启用且有未保存改动时，「保存」按钮高亮，离开页面前 `beforeRouteLeave` 提示
- 测连通成功后在面板内显示 IP + 国旗（复用 `flagUrl()`）

### 6.2 「添加代理」「编辑代理」三个表单的 toggle

`ProxiesView.vue` 现有结构：
- 「添加代理」`BaseDialog` 内 tab 切换：标准添加（`createMode === 'standard'`） / 快捷添加（`createMode === 'batch'`，i18n key `batchAdd` 中文显示「快捷添加」）
- 「编辑代理」单独的 `BaseDialog`

三处都加同一个 `<ChainProxyToggle>` 组件：

```
┌─ 是否经翻墙代理跳板 ──────────────────────────┐
│ ☑  开启后，本代理出口请求会先经翻墙代理跳板   │
│                                                │
│ ⓘ 当前全局翻墙代理：已启用 socks5://127.0.0.1:7890│
│   （或：当前全局翻墙代理未启用，此选项暂不生效）│
└────────────────────────────────────────────────┘
```

行为：
- **标准添加初始值** = 当前全局 `chainProxyConfig.enabled`（从 store 拿）
- **快捷添加初始值** = 同上，整批共用一个值（顶部一个 checkbox，提交时 `proxies` 数组里每条都带这个 `via_chain`）
- **编辑表单初始值** = `editingProxy.via_chain`
- 当全局翻墙代理未启用时，三处都显示提示「此选项暂不生效」，但 checkbox 仍可勾选并保存——以便管理员预先勾好，等到开全局后立即生效

实现细节：
- 新建组件 `frontend/src/components/admin/proxies/ChainProxyToggle.vue`，props: `modelValue: boolean`, `globalEnabled: boolean`, `globalHost?: string`, `globalPort?: number`
- 全局状态从 `frontend/src/stores/chainProxy.ts`（新建 Pinia store）取。store 在 `App.vue` mounted 时初始化一次，通过 chainProxyAPI.get() 拉取；ChainProxyPanel 保存成功后 `store.refresh()`
- 表单提交：standard / edit 直接把 `via_chain` 字段塞进 payload；batch 把同一个值塞进每个解析出的 item

### 6.3 列表行徽章

`ProxiesView` 现有表格在「协议」列旁边或行尾加一个细徽章：
- `via_chain=true && globalEnabled=true` → 蓝色 `🔗 跳板中`
- `via_chain=true && !globalEnabled` → 灰色 `🔗 跳板已启用（待全局开启）`
- `via_chain=false` → 不显示

复用现有 `badge` class，避免新增样式。

### 6.4 API 客户端

新建 `frontend/src/api/admin/chainProxy.ts`：

```ts
export interface ChainProxyConfig {
  enabled: boolean
  protocol: '' | 'http' | 'https' | 'socks5' | 'socks5h'
  host: string
  port: number | ''
  username: string
  has_password: boolean
}

export interface ChainProxyTestResult {
  success: boolean
  message: string
  latency_ms: number
  ip_address?: string
}

export const chainProxyAPI = {
  get(): Promise<ChainProxyConfig>,
  update(payload: Partial<ChainProxyConfig> & { password?: string | null; clear_password?: boolean }): Promise<ChainProxyConfig>,
  test(payload: { /* same shape */ }): Promise<ChainProxyTestResult>,
}
```

### 6.5 全局状态横幅

`ProxiesView` 在表格上方挂一行薄薄的 `Banner`（仅在 `globalEnabled && hasViaChainProxy` 时显示）：「翻墙代理已启用 · socks5://host:port · 当前 N 条出口代理参与跳板」。点击横幅滚到顶部 chain panel。

## 7. 出口代理测试集成

`/admin/proxies/:id/test` 与 `/admin/proxies/:id/quality-check`：

- 走与生产一致的 dialer：当 `proxy.ViaChain && globalChainEnabled` → 测试也经链 → 测出来的 IP 才是真实落地 IP；其余情形按"直连出口"测试
- 响应增加 `chained: bool` 字段（用 `chained` 而非 `via_chain` 避免与 proxy 表上的字段同名混淆），前端在结果旁挂个小图标（`shield-check` 等）告诉用户"这次测试经过了翻墙跳板"

实现：`adminService.TestProxy` / `CheckProxyQuality` 内部构造的 transport 走新 chain helper，并把"实际是否链式"回传。

## 8. 错误处理

| 场景 | 行为 |
|---|---|
| chain 配置半成品（enabled=true 但缺字段） | PUT 返回 422，不写入 |
| chain 启用但 dial parent 失败 | 包成 `ErrChainDialFailed`，记入 ops 错误事件（`appendOpsUpstreamError` `Stage="chain_dial"`），现有重试逻辑保留 |
| chain dial 成功但 dial exit 失败 | `ErrChainExitDialFailed`，同样记入 ops |
| chain 协议组合不支持（理论上被校验挡住） | 启动时与 admin handler 双重校验 |
| chain 启用但当前账号未配出口代理 | 直连，不报错（与"仅作用于已配出口代理的账号"一致） |
| chain 启用但当前账号的 exit proxy `via_chain=false` | 直连出口，不经链；与全局未启用语义一致 |
| chain 配置变更后 transport 未失效 | 由缓存键中的 `chainKey` 保证，失效后自动重建 |
| 老 proxy 行迁移后 `via_chain` 字段不存在被读到 | Ent schema 默认 true + migration `NOT NULL DEFAULT TRUE`，DB 层兜底 |

ops 错误日志在 `OpsErrorLogTable.vue` 已有的列里展示，无需 UI 改动。

## 9. 测试

### 后端
- `proxyutil/chain_dialer_test.go` — 4×4 协议矩阵：用本地起的 mock CONNECT 代理 + mock SOCKS5（如已有 `go.sum` 内含 `armon/go-socks5` / `things-go/go-socks5` 等可复用，否则手搓最小 SOCKS5 handshake，约 60 行），验证字节级穿透
- `repository/http_upstream_chain_test.go` — `viaChain` 真假 × 全局开关真假 四象限：transport 失效、cache key 区分、TLS 指纹 + chain 组合
- `handler/admin/chain_proxy_handler_test.go` — GET/PUT/test 三个端点；password 三态语义；权限 401/403
- `handler/admin/proxy_handler_test.go` — Create/Update/BatchCreate 含 `via_chain` 字段；ViaChain=nil 时取全局 enabled 兜底默认
- `service/setting_service_chain_test.go` — 缓存读取/失效；半成品配置写入被拒
- `repository/proxy_repo_integration_test.go` — 老数据迁移后 via_chain=true；新写入受字段控制
- `service/admin_service_test.go` — TestProxy / CheckQuality 在 viaChain 真假分支下走对应路径
- `internal/integration/chain_proxy_e2e_test.go`（`-tags=e2e`）— 完整链：起一个 SOCKS5 + 一个 HTTP CONNECT + 一个上游 echo server，验证 viaChain=true 经过两跳、viaChain=false 仅一跳

### 前端
- `ChainProxyPanel.spec.ts` — 表单校验、密码三态（不动 / 清空 / 覆盖）、保存 loading、测试结果展示
- `ChainProxyToggle.spec.ts` — 三个表单的初始值取自全局 enabled；批量添加时整批共享一个值；全局未启用时显示提示且仍可勾
- `chainProxy.api.spec.ts` — API 客户端 happy/error path
- `chainProxy.store.spec.ts` — Pinia store 初始化、刷新、与 ChainProxyPanel 保存后联动

## 10. 反模式注意事项（CLAUDE.md 内提到的、本设计需要规避的）

- ⚠️ **ent schema 改了**（`proxies.via_chain`）→ **必须 `go generate ./ent`** 并提交生成产物
- ⚠️ **新增 migration 文件** `backend/migrations/NNN_proxies_add_via_chain.sql`，编号取当前最大 +1；一旦提交不可改，要补只能新增
- ⚠️ **修改 `HTTPUpstream` interface 签名**（`Do` / `DoWithTLS` 加 `viaChain bool`）→ 必须把所有 stub / mock 一起改全；`grep "type.*Stub.*HTTPUpstream\|type.*Mock.*HTTPUpstream"` 逐个对应；CI build 报 "does not implement interface" 就是漏了
- ✅ 没新增长期后台 service → 不需要在 `provideCleanup()` 注册
- ⚠️ chain handler + ProxyService 注入了新依赖（HTTPUpstream + SettingService + chainProxyCache）→ **必须 `go generate ./cmd/server`** 重新生成 wire_gen.go
- ✅ 路由 `/admin/proxies/chain` 在 `/admin` 前缀下，已被 `embed_on.go` 的 bypass 清单覆盖（`/api`、`/admin`、`/setup` 等已 bypass），无需新增
- ✅ commit message 用中文，type 前缀英文
- ✅ frontend 改 `package.json` 时同步提交 `pnpm-lock.yaml`（本次只改 .ts/.vue，不动依赖）

## 11. Out of scope（明确不做）

- 多翻墙代理的负载均衡 / 故障转移
- 链式三跳及以上
- 每个出口代理绑独立的父代理
- 翻墙代理的延迟统计 / 历史曲线（先做基本可用，后续再说）

## 12. 实施顺序建议（给 writing-plans 参考）

1. **schema 层**：ent schema 加 `via_chain` + `go generate ./ent` + migration `NNN_proxies_add_via_chain.sql` + repo 单测
2. **settings 层**：6 个 chain settings key 定义 + 进程内缓存 + 失效回调 + 单测（无 UI、无路由）
3. **dialer 层**：`proxyutil.ChainDialer` + 4×4 矩阵单测；`ConfigureTransportProxyChain` helper
4. **TLS 指纹层**：`tlsfingerprint` dialer 加 `WithParentDialer`，回归现有 TLS-FP 单测
5. **HTTPUpstream 接口改动**：`Do` / `DoWithTLS` 加 `viaChain bool`；改全所有 stub / mock；缓存键扩 chainKey；回归集成测试
6. **调用方 mechanical pass**：所有 `proxyURL = account.Proxy.URL()` 处补 `viaChain := proxy != nil && proxy.ViaChain`，签名一并补全
7. **出口代理 CRUD 接入 via_chain**：handler + service input + DTO；服务端 nil 兜底默认；批量保留同语义
8. **chain 配置端点**：handler + 路由 + wire 接入（`go generate ./cmd/server`）
9. **前端 store + API 客户端 + ChainProxyPanel + ChainProxyToggle + ProxiesView 集成**：含三个表单 toggle、行徽章、横幅
10. **出口代理 Test / CheckQuality**：走对应链路；响应 `chained` 字段；前端展示
11. **e2e 集成测试**：完整两跳路径打通
