# 翻墙代理（Upstream Proxy Chain）实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在 `/admin/proxies` 增加单条全局"翻墙代理"配置 + 每条出口代理 `via_chain` 开关，让出口请求按需经翻墙代理跳板（本机 → 翻墙 → 出口 → 上游）。

**Architecture:** 全局翻墙配置存 settings 键值表 + 60s 进程内缓存；每个出口代理新增 `via_chain` 布尔字段；接入点统一在 `httpUpstream`（接口加 `viaChain bool`），通过新增的 `proxyutil.ChainDialer` 在 4×4 协议组合下嵌套 dial。业务层只在调用 `httpUpstream` 处补一个 `viaChain := proxy != nil && proxy.ViaChain`，其它逻辑零改动。

**Tech Stack:** Go 1.26.3 / Gin / Ent ORM / Wire / `golang.org/x/net/proxy` / `imroc/req`；Vue 3.4 / Vite 5 / TypeScript / Pinia / pnpm；PostgreSQL 15+。

**Spec:** `docs/superpowers/specs/2026-05-15-upstream-proxy-chain-design.md`

---

## File Structure

### 后端新建
- `backend/migrations/136_proxies_add_via_chain.sql` — 字段迁移
- `backend/internal/pkg/proxyutil/chain_dialer.go` — 4×4 协议链式 dialer
- `backend/internal/pkg/proxyutil/chain_dialer_test.go` — 字节级穿透测试
- `backend/internal/handler/admin/chain_proxy_handler.go` — chain 配置端点
- `backend/internal/handler/admin/chain_proxy_handler_test.go` — handler 单测
- `backend/internal/repository/http_upstream_chain_test.go` — chain 接入回归
- `backend/internal/integration/chain_proxy_e2e_test.go` — 端到端
- `backend/internal/service/setting_service_chain_test.go` — chain 配置缓存

### 后端修改
- `backend/ent/schema/proxy.go` — 加 `via_chain` 字段
- `backend/ent/*` — `go generate ./ent` 重生成（多个文件）
- `backend/internal/service/proxy.go` — 模型加 `ViaChain bool`
- `backend/internal/service/proxy_service.go` — `Create/UpdateProxyRequest` 加 `ViaChain`
- `backend/internal/repository/proxy_repo.go` — 读写 `ViaChain` 字段
- `backend/internal/service/domain_constants.go` — 加 6 个 `SettingKeyChain*`
- `backend/internal/service/setting_service.go` — chain 配置 getter / cache / 失效回调
- `backend/internal/service/admin_service.go` — `Create/UpdateProxyInput` 加 `ViaChain`，`TestProxy/CheckProxyQuality` 走链
- `backend/internal/service/http_upstream_port.go` — 接口加 `viaChain bool`
- `backend/internal/repository/http_upstream.go` — 新签名实现 + chainKey + chain dialer 接入
- `backend/internal/pkg/tlsfingerprint/dialer.go` — 加 `WithParentDialer` 选项
- `backend/internal/handler/admin/proxy_handler.go` — 三个请求结构加 `ViaChain *bool`
- `backend/internal/handler/dto/types.go` — `Proxy` DTO 加 `via_chain bool`
- `backend/internal/handler/dto/mappers.go` — 映射 `via_chain`
- `backend/internal/server/routes/admin.go` — 注册 chain 路由
- `backend/cmd/server/wire.go` — 加 ChainProxyHandler provider
- `backend/cmd/server/wire_gen.go` — `go generate ./cmd/server` 重生成
- 全部业务调用 `httpUpstream.Do/DoWithTLS` 处（详见 Task 8 列表）
- 所有 `httpUpstreamStub` / `queuedHTTPUpstreamStub` 测试桩（详见 Task 7 列表）

### 前端新建
- `frontend/src/api/admin/chainProxy.ts` — API 客户端
- `frontend/src/stores/chainProxy.ts` — Pinia store
- `frontend/src/components/admin/proxies/ChainProxyPanel.vue` — 顶部全局面板
- `frontend/src/components/admin/proxies/ChainProxyToggle.vue` — 表单内复用 toggle
- `frontend/src/components/admin/proxies/__tests__/ChainProxyPanel.spec.ts`
- `frontend/src/components/admin/proxies/__tests__/ChainProxyToggle.spec.ts`
- `frontend/src/api/admin/__tests__/chainProxy.api.spec.ts`
- `frontend/src/stores/__tests__/chainProxy.store.spec.ts`

### 前端修改
- `frontend/src/views/admin/ProxiesView.vue` — 挂载面板 + 三表单 toggle + 行徽章 + 横幅
- `frontend/src/types/index.ts` — `Proxy` 加 `via_chain: boolean`
- `frontend/src/i18n/locales/zh.ts` 与 `en.ts` — 新增 chain 相关 i18n key

---

## Task 1: 出口代理表加 `via_chain` 字段（Ent schema + migration）

**Files:**
- Modify: `backend/ent/schema/proxy.go`
- Create: `backend/migrations/136_proxies_add_via_chain.sql`
- Modify: `backend/ent/*`（自动生成）
- Test: `backend/internal/repository/proxy_repo_integration_test.go`（追加用例）

- [ ] **Step 1: 写失败的 repo 集成测试**

在 `backend/internal/repository/proxy_repo_integration_test.go` 末尾 append：

```go
// 注意：repo 层无法验证"未设默认 true"——Go bool 零值是 false，
// repo.Create 无条件 SetViaChain(false) 会绕过 Ent default(true)。
// 默认值的 fallback 由 service 层（Task 9）通过 *bool nil 兜底实现。
// repo 层只做 round-trip 验证：写什么读什么。
func TestProxyRepo_ViaChain_PersistsTrue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pg, cleanup := startPGForRepo(t)
	defer cleanup()
	repo := NewProxyRepo(pg)

	p := &service.Proxy{
		Name: "exit-1", Protocol: "http", Host: "127.0.0.1", Port: 8080,
		Status: service.StatusActive, ViaChain: true,
	}
	require.NoError(t, repo.Create(ctx, p))

	got, err := repo.GetByID(ctx, p.ID)
	require.NoError(t, err)
	require.True(t, got.ViaChain)
}

func TestProxyRepo_ViaChain_PersistsFalse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pg, cleanup := startPGForRepo(t)
	defer cleanup()
	repo := NewProxyRepo(pg)

	p := &service.Proxy{
		Name: "exit-2", Protocol: "socks5", Host: "127.0.0.1", Port: 1080,
		Status: service.StatusActive, ViaChain: false,
	}
	require.NoError(t, repo.Create(ctx, p))

	got, err := repo.GetByID(ctx, p.ID)
	require.NoError(t, err)
	require.False(t, got.ViaChain)
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
cd backend
go test -tags=integration -run TestProxyRepo_ViaChain ./internal/repository/...
```

预期：编译失败 `service.Proxy.ViaChain undefined`

- [ ] **Step 3: 改 ent schema**

`backend/ent/schema/proxy.go` Fields() 末尾追加：

```go
field.Bool("via_chain").
    Default(true).
    Comment("当全局翻墙代理启用时，此出口代理是否经翻墙跳板；为 false 则始终直连出口"),
```

- [ ] **Step 4: 跑 ent 代码生成**

```bash
cd backend
go generate ./ent
```

预期：`backend/ent/proxy.go` / `proxy_create.go` / `proxy_update.go` / `mutation.go` / `migrate/schema.go` 等多个文件被改写；产物必须随后随 PR 提交。

- [ ] **Step 5: 写迁移 SQL**

`backend/migrations/136_proxies_add_via_chain.sql`：

```sql
-- 出口代理增加是否经全局翻墙代理跳板的开关
ALTER TABLE proxies
    ADD COLUMN IF NOT EXISTS via_chain BOOLEAN NOT NULL DEFAULT TRUE;
```

- [ ] **Step 6: 在 service.Proxy 上加字段**

`backend/internal/service/proxy.go` `Proxy` struct 末尾加：

```go
type Proxy struct {
	ID        int64
	Name      string
	Protocol  string
	Host      string
	Port      int
	Username  string
	Password  string
	Status    string
	ViaChain  bool
	CreatedAt time.Time
	UpdatedAt time.Time
}
```

- [ ] **Step 7: 在 proxy_repo 读写映射 ViaChain**

打开 `backend/internal/repository/proxy_repo.go`，在 ent ↔ service.Proxy 转换的两条路径上加 `via_chain` 字段：
- `entToService(p *ent.Proxy) *service.Proxy` 类似函数：增加 `ViaChain: p.ViaChain`
- `Create` / `Update` 写入路径：`builder.SetViaChain(proxy.ViaChain)`

逐字段 grep `ProxyID` / `Status` 已有写入处，照样在旁加 `ViaChain` 一行即可。

- [ ] **Step 8: 跑迁移 + 测试通过**

```bash
cd backend
go test -tags=integration -run TestProxyRepo_ViaChain ./internal/repository/...
```

预期：两条新增用例 PASS。testcontainers 启动会跑全部 migrations 包含 136。

- [ ] **Step 9: 跑全量回归**

```bash
cd backend
go test -tags=unit ./...
go test -tags=integration ./internal/repository/...
```

预期：全 PASS（重点观察 proxy_repo / admin_service / fixtures 相关）。

- [ ] **Step 10: commit**

```bash
git add backend/ent/schema/proxy.go backend/ent/ backend/migrations/136_proxies_add_via_chain.sql \
        backend/internal/service/proxy.go backend/internal/repository/proxy_repo.go \
        backend/internal/repository/proxy_repo_integration_test.go
git commit -m "feat(proxy): 出口代理表新增 via_chain 字段

新增 boolean 字段标记此出口代理是否参与全局翻墙跳板；默认 true，存量数据
经迁移自动获得 true，与原'全局开了一刀切'语义对齐。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 2: Settings 层（6 个 chain key + 进程内缓存 + 失效回调）

**Files:**
- Modify: `backend/internal/service/domain_constants.go`
- Create: `backend/internal/service/chain_proxy_setting.go`
- Create: `backend/internal/service/setting_service_chain_test.go`

- [ ] **Step 1: 写失败的缓存测试**

`backend/internal/service/setting_service_chain_test.go`：

```go
package service

import (
	"context"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type memorySettingRepo struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemorySettingRepo() *memorySettingRepo { return &memorySettingRepo{data: map[string]string{}} }

func (r *memorySettingRepo) Get(_ context.Context, k string) (*Setting, error) {
	r.mu.Lock(); defer r.mu.Unlock()
	v, ok := r.data[k]
	if !ok { return nil, ErrSettingNotFound }
	return &Setting{Key: k, Value: v}, nil
}
func (r *memorySettingRepo) GetValue(_ context.Context, k string) (string, error) {
	r.mu.Lock(); defer r.mu.Unlock()
	return r.data[k], nil
}
func (r *memorySettingRepo) Set(_ context.Context, k, v string) error {
	r.mu.Lock(); defer r.mu.Unlock(); r.data[k] = v; return nil
}
func (r *memorySettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock(); defer r.mu.Unlock()
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.data[k]; ok { out[k] = v }
	}
	return out, nil
}
func (r *memorySettingRepo) SetMultiple(_ context.Context, m map[string]string) error {
	r.mu.Lock(); defer r.mu.Unlock()
	for k, v := range m { r.data[k] = v }
	return nil
}
func (r *memorySettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.Lock(); defer r.mu.Unlock()
	out := map[string]string{}
	for k, v := range r.data { out[k] = v }
	return out, nil
}
func (r *memorySettingRepo) Delete(_ context.Context, k string) error {
	r.mu.Lock(); defer r.mu.Unlock(); delete(r.data, k); return nil
}

func TestSettingService_ChainProxyCache_DisabledByDefault(t *testing.T) {
	ctx := context.Background()
	repo := newMemorySettingRepo()
	s := NewSettingService(repo, &config.Config{})
	s.InvalidateChainProxyCache()

	cfg, err := s.GetChainProxy(ctx)
	require.NoError(t, err)
	require.False(t, cfg.Enabled)
	require.Nil(t, cfg.ParsedURL)
}

func TestSettingService_ChainProxyCache_EnabledRoundTrip(t *testing.T) {
	ctx := context.Background()
	repo := newMemorySettingRepo()
	s := NewSettingService(repo, &config.Config{})

	require.NoError(t, repo.SetMultiple(ctx, map[string]string{
		SettingKeyChainProxyEnabled:  "true",
		SettingKeyChainProxyProtocol: "socks5",
		SettingKeyChainProxyHost:     "127.0.0.1",
		SettingKeyChainProxyPort:     "7890",
		SettingKeyChainProxyUsername: "u",
		SettingKeyChainProxyPassword: "p",
	}))
	s.InvalidateChainProxyCache()

	cfg, err := s.GetChainProxy(ctx)
	require.NoError(t, err)
	require.True(t, cfg.Enabled)
	require.NotNil(t, cfg.ParsedURL)
	require.Equal(t, "socks5://u:p@127.0.0.1:7890", cfg.ParsedURL.String())
	require.NotEmpty(t, cfg.FpHash)
}

func TestSettingService_ChainProxyCache_RejectsIncomplete(t *testing.T) {
	ctx := context.Background()
	repo := newMemorySettingRepo()
	s := NewSettingService(repo, &config.Config{})

	require.NoError(t, repo.SetMultiple(ctx, map[string]string{
		SettingKeyChainProxyEnabled:  "true",
		SettingKeyChainProxyProtocol: "socks5",
		// host & port 缺失
	}))
	s.InvalidateChainProxyCache()

	cfg, err := s.GetChainProxy(ctx)
	require.NoError(t, err)
	require.False(t, cfg.Enabled, "半成品配置必须降级为禁用")
	require.Nil(t, cfg.ParsedURL)
}

func TestSettingService_ChainProxyCache_InvalidateBetweenReads(t *testing.T) {
	ctx := context.Background()
	repo := newMemorySettingRepo()
	s := NewSettingService(repo, &config.Config{})
	require.NoError(t, repo.SetMultiple(ctx, map[string]string{
		SettingKeyChainProxyEnabled:  "true",
		SettingKeyChainProxyProtocol: "http",
		SettingKeyChainProxyHost:     "p.example.com",
		SettingKeyChainProxyPort:     "8080",
	}))
	s.InvalidateChainProxyCache()

	c1, _ := s.GetChainProxy(ctx)
	require.True(t, c1.Enabled)

	require.NoError(t, repo.Set(ctx, SettingKeyChainProxyEnabled, "false"))
	c2, _ := s.GetChainProxy(ctx)
	require.True(t, c2.Enabled, "TTL 内复用缓存")

	s.InvalidateChainProxyCache()
	c3, _ := s.GetChainProxy(ctx)
	require.False(t, c3.Enabled, "失效后立即拿到新值")
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
cd backend
go test -tags=unit -run TestSettingService_ChainProxyCache ./internal/service/...
```

预期：编译失败 `SettingKeyChainProxyEnabled undefined` / `GetChainProxy undefined`。

- [ ] **Step 3: 加 6 个 setting key 常量**

`backend/internal/service/domain_constants.go` 找到现有 `SettingKey*` 常量区，追加：

```go
const (
	SettingKeyChainProxyEnabled  = "proxy.chain.enabled"
	SettingKeyChainProxyProtocol = "proxy.chain.protocol"
	SettingKeyChainProxyHost     = "proxy.chain.host"
	SettingKeyChainProxyPort     = "proxy.chain.port"
	SettingKeyChainProxyUsername = "proxy.chain.username"
	SettingKeyChainProxyPassword = "proxy.chain.password"
)
```

- [ ] **Step 4: 实现 ChainProxyConfig + cache + getter**

新建 `backend/internal/service/chain_proxy_setting.go`：

```go
package service

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

type ChainProxyConfig struct {
	Enabled   bool
	Protocol  string
	Host      string
	Port      int
	Username  string
	Password  string
	ParsedURL *url.URL
	FpHash    string
}

type cachedChainProxy struct {
	cfg       *ChainProxyConfig
	expiresAt int64
}

const (
	chainProxyCacheTTL  = 60 * time.Second
	chainProxyErrorTTL  = 5 * time.Second
	chainProxyDBTimeout = 5 * time.Second
	chainProxyCacheKey  = "chain_proxy"
)

var (
	chainProxyCache atomic.Value
	chainProxySF    singleflight.Group
)

func (s *SettingService) GetChainProxy(ctx context.Context) (*ChainProxyConfig, error) {
	if v := chainProxyCache.Load(); v != nil {
		if c, ok := v.(*cachedChainProxy); ok && c != nil && time.Now().UnixNano() < c.expiresAt {
			return c.cfg, nil
		}
	}
	result, err, _ := chainProxySF.Do(chainProxyCacheKey, func() (any, error) {
		dbCtx, cancel := context.WithTimeout(context.Background(), chainProxyDBTimeout)
		defer cancel()
		_ = ctx
		cfg, loadErr := s.loadChainProxyFromDB(dbCtx)
		if loadErr != nil {
			chainProxyCache.Store(&cachedChainProxy{
				cfg:       &ChainProxyConfig{},
				expiresAt: time.Now().Add(chainProxyErrorTTL).UnixNano(),
			})
			return &ChainProxyConfig{}, loadErr
		}
		chainProxyCache.Store(&cachedChainProxy{
			cfg:       cfg,
			expiresAt: time.Now().Add(chainProxyCacheTTL).UnixNano(),
		})
		return cfg, nil
	})
	cfg, _ := result.(*ChainProxyConfig)
	if cfg == nil {
		cfg = &ChainProxyConfig{}
	}
	return cfg, err
}

func (s *SettingService) InvalidateChainProxyCache() {
	chainProxyCache.Store((*cachedChainProxy)(nil))
	chainProxySF.Forget(chainProxyCacheKey)
}

func (s *SettingService) loadChainProxyFromDB(ctx context.Context) (*ChainProxyConfig, error) {
	keys := []string{
		SettingKeyChainProxyEnabled,
		SettingKeyChainProxyProtocol,
		SettingKeyChainProxyHost,
		SettingKeyChainProxyPort,
		SettingKeyChainProxyUsername,
		SettingKeyChainProxyPassword,
	}
	values, err := s.settingRepo.GetMultiple(ctx, keys)
	if err != nil {
		return nil, fmt.Errorf("load chain proxy settings: %w", err)
	}
	cfg := &ChainProxyConfig{
		Protocol: values[SettingKeyChainProxyProtocol],
		Host:     values[SettingKeyChainProxyHost],
		Username: values[SettingKeyChainProxyUsername],
		Password: values[SettingKeyChainProxyPassword],
	}
	if p, perr := strconv.Atoi(values[SettingKeyChainProxyPort]); perr == nil {
		cfg.Port = p
	}
	enabled := values[SettingKeyChainProxyEnabled] == "true"
	if enabled && cfg.Protocol != "" && cfg.Host != "" && cfg.Port > 0 {
		u := &url.URL{
			Scheme: cfg.Protocol,
			Host:   net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		}
		if cfg.Username != "" {
			if cfg.Password != "" {
				u.User = url.UserPassword(cfg.Username, cfg.Password)
			} else {
				u.User = url.User(cfg.Username) // 避免 "scheme://u:@host" 尾随冒号
			}
		}
		cfg.Enabled = true
		cfg.ParsedURL = u
		sum := sha1.Sum([]byte(u.String()))
		cfg.FpHash = hex.EncodeToString(sum[:])
	}
	return cfg, nil
}
```

- [ ] **Step 5: 在 SettingService 已有 `RefreshGatewayForwardingCache` 等失效回调旁挂 chain 失效**

打开 `backend/internal/service/setting_service.go` 找到 line ~1737 附近 `s.onUpdate()` 之前那段——同一个回调里把 chain 缓存也清了：

```go
s.InvalidateChainProxyCache()
if s.onUpdate != nil {
    s.onUpdate()
}
```

并在 `setting_service.go` 内任何一处直接 `SetMultiple(...)` 后已调用的 cache refresh 流程里追加 `s.InvalidateChainProxyCache()`，以保证 chain key 改了立即生效。

- [ ] **Step 6: 跑测试通过**

```bash
cd backend
go test -tags=unit -run TestSettingService_ChainProxyCache ./internal/service/...
```

预期：4 条 PASS。

- [ ] **Step 7: 全量 service 单测回归**

```bash
cd backend
go test -tags=unit ./internal/service/...
```

预期：原有用例不受影响。

- [ ] **Step 8: commit**

```bash
git add backend/internal/service/domain_constants.go \
        backend/internal/service/chain_proxy_setting.go \
        backend/internal/service/setting_service_chain_test.go \
        backend/internal/service/setting_service.go
git commit -m "feat(setting): 增加翻墙代理全局配置（6 个 setting key + 60s 进程内缓存）

settings 表新增 proxy.chain.{enabled,protocol,host,port,username,password}；
SettingService 提供 GetChainProxy / InvalidateChainProxyCache；半成品配置
（enabled=true 但缺字段）安全降级为 disabled。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 3: 链式 dialer（`proxyutil.ChainDialer` + 4×4 协议矩阵测试）

**Files:**
- Create: `backend/internal/pkg/proxyutil/chain_dialer.go`
- Create: `backend/internal/pkg/proxyutil/chain_dialer_test.go`
- Create: `backend/internal/pkg/proxyutil/chain_test_helpers.go`（mock SOCKS5/HTTP CONNECT 服务器）

- [ ] **Step 1: 写 mock 代理服务器辅助代码**

`backend/internal/pkg/proxyutil/chain_test_helpers.go`（仅在测试构建标签下编译；放 `unit` tag）：

```go
//go:build unit

package proxyutil

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"
)

func startMockHTTPConnect(t *testing.T) (addr string, targets <-chan string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatalf("listen: %v", err) }
	ch := make(chan string, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil { return }
			go handleConnect(c, ch)
		}
	}()
	return ln.Addr().String(), ch, func() { _ = ln.Close() }
}

func handleConnect(c net.Conn, targets chan<- string) {
	defer c.Close()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil || req.Method != http.MethodConnect { return }
	target := req.Host
	targets <- target
	dst, err := net.Dial("tcp", target)
	if err != nil {
		_, _ = c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}
	defer dst.Close()
	_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\n\r\n"))
	go io.Copy(dst, br)
	_, _ = io.Copy(c, dst)
}

func startMockSOCKS5(t *testing.T) (addr string, targets <-chan string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatalf("listen: %v", err) }
	ch := make(chan string, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil { return }
			go handleSOCKS5(c, ch)
		}
	}()
	return ln.Addr().String(), ch, func() { _ = ln.Close() }
}

func handleSOCKS5(c net.Conn, targets chan<- string) {
	defer c.Close()
	buf := make([]byte, 262)
	if _, err := io.ReadFull(c, buf[:2]); err != nil { return }
	if buf[0] != 0x05 { return }
	nMethods := int(buf[1])
	if _, err := io.ReadFull(c, buf[:nMethods]); err != nil { return }
	if _, err := c.Write([]byte{0x05, 0x00}); err != nil { return }
	if _, err := io.ReadFull(c, buf[:4]); err != nil { return }
	if buf[1] != 0x01 { return }
	var host string
	switch buf[3] {
	case 0x01:
		if _, err := io.ReadFull(c, buf[:4]); err != nil { return }
		host = net.IP(buf[:4]).String()
	case 0x03:
		if _, err := io.ReadFull(c, buf[:1]); err != nil { return }
		ln := int(buf[0])
		if _, err := io.ReadFull(c, buf[:ln]); err != nil { return }
		host = string(buf[:ln])
	default:
		return
	}
	if _, err := io.ReadFull(c, buf[:2]); err != nil { return }
	port := binary.BigEndian.Uint16(buf[:2])
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	targets <- target
	dst, err := net.Dial("tcp", target)
	if err != nil {
		_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer dst.Close()
	_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	go io.Copy(dst, c)
	_, _ = io.Copy(c, dst)
}

func startEchoServer(t *testing.T) (host string, port int, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatalf("listen: %v", err) }
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil { return }
			go func(c net.Conn) { defer c.Close(); _, _ = io.Copy(c, c) }(c)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port, func() { _ = ln.Close() }
}
```

- [ ] **Step 2: 写 4×4 协议矩阵失败测试**

`backend/internal/pkg/proxyutil/chain_dialer_test.go`：

```go
//go:build unit

package proxyutil

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestChainDialer_NilParent(t *testing.T) {
	_, err := ChainDialer(nil, &url.URL{Scheme: "socks5", Host: "x:1"})
	require.Error(t, err)
}

func TestChainDialer_NilExit(t *testing.T) {
	_, err := ChainDialer(&url.URL{Scheme: "socks5", Host: "x:1"}, nil)
	require.Error(t, err)
}

func TestChainDialer_UnsupportedScheme(t *testing.T) {
	_, err := ChainDialer(&url.URL{Scheme: "ftp", Host: "x:1"}, &url.URL{Scheme: "socks5", Host: "y:2"})
	require.Error(t, err)
}

func TestChainDialer_Matrix(t *testing.T) {
	echoHost, echoPort, closeEcho := startEchoServer(t)
	defer closeEcho()
	echoTarget := fmt.Sprintf("%s:%d", echoHost, echoPort)

	cases := []struct {
		name        string
		parentScheme string
		exitScheme   string
		startParent func(*testing.T) (string, <-chan string, func())
		startExit   func(*testing.T) (string, <-chan string, func())
	}{
		{"socks5_socks5", "socks5", "socks5", startMockSOCKS5, startMockSOCKS5},
		{"socks5_http", "socks5", "http", startMockSOCKS5, startMockHTTPConnect},
		{"http_socks5", "http", "socks5", startMockHTTPConnect, startMockSOCKS5},
		{"http_http", "http", "http", startMockHTTPConnect, startMockHTTPConnect},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parentAddr, parentTargets, closeP := tc.startParent(t)
			defer closeP()
			exitAddr, exitTargets, closeE := tc.startExit(t)
			defer closeE()

			parentURL, _ := url.Parse(tc.parentScheme + "://" + parentAddr)
			exitURL, _ := url.Parse(tc.exitScheme + "://" + exitAddr)

			d, err := ChainDialer(parentURL, exitURL)
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			conn, err := d.DialContext(ctx, "tcp", echoTarget)
			require.NoError(t, err)
			defer conn.Close()

			payload := []byte("ping-" + tc.name)
			_, err = conn.Write(payload)
			require.NoError(t, err)
			buf := make([]byte, len(payload))
			_, err = conn.Read(buf)
			require.NoError(t, err)
			require.Equal(t, payload, buf)

			select {
			case got := <-parentTargets:
				require.Equal(t, exitAddr, got, "parent 应见到 exit 的地址")
			case <-time.After(2 * time.Second):
				t.Fatal("parent 未收到 dial 目标")
			}
			select {
			case got := <-exitTargets:
				require.Equal(t, echoTarget, got, "exit 应见到最终目标")
			case <-time.After(2 * time.Second):
				t.Fatal("exit 未收到最终目标")
			}
		})
	}
}
```

- [ ] **Step 3: 跑测试确认失败**

```bash
cd backend
go test -tags=unit -run TestChainDialer ./internal/pkg/proxyutil/...
```

预期：编译失败 `ChainDialer undefined`。

- [ ] **Step 4: 实现 ChainDialer**

`backend/internal/pkg/proxyutil/chain_dialer.go`：

```go
package proxyutil

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

func ChainDialer(parent, exit *url.URL) (proxy.ContextDialer, error) {
	if parent == nil { return nil, fmt.Errorf("chain dialer: parent is nil") }
	if exit == nil { return nil, fmt.Errorf("chain dialer: exit is nil") }
	if !isSupportedScheme(parent.Scheme) {
		return nil, fmt.Errorf("chain dialer: unsupported parent scheme: %s", parent.Scheme)
	}
	if !isSupportedScheme(exit.Scheme) {
		return nil, fmt.Errorf("chain dialer: unsupported exit scheme: %s", exit.Scheme)
	}
	parentDialer, err := makeHopDialer(parent, &netDialerCtx{})
	if err != nil { return nil, fmt.Errorf("chain dialer: parent: %w", err) }
	exitDialer, err := makeHopDialer(exit, parentDialer)
	if err != nil { return nil, fmt.Errorf("chain dialer: exit: %w", err) }
	return exitDialer, nil
}

func isSupportedScheme(s string) bool {
	switch strings.ToLower(s) {
	case "http", "https", "socks5", "socks5h":
		return true
	}
	return false
}

func makeHopDialer(hop *url.URL, inner proxy.ContextDialer) (proxy.ContextDialer, error) {
	switch strings.ToLower(hop.Scheme) {
	case "socks5", "socks5h":
		return &socks5HopDialer{hop: hop, inner: inner}, nil
	case "http", "https":
		return &httpConnectDialer{hop: hop, inner: inner, useTLS: strings.EqualFold(hop.Scheme, "https")}, nil
	}
	return nil, fmt.Errorf("makeHopDialer: unsupported scheme: %s", hop.Scheme)
}

type netDialerCtx struct{}

func (n *netDialerCtx) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 30 * time.Second}
	return d.DialContext(ctx, network, addr)
}

// ---- HTTP CONNECT hop ----

type httpConnectDialer struct {
	hop    *url.URL
	inner  proxy.ContextDialer
	useTLS bool
}

func (d *httpConnectDialer) DialContext(ctx context.Context, _, addr string) (net.Conn, error) {
	conn, err := d.inner.DialContext(ctx, "tcp", d.hop.Host)
	if err != nil { return nil, fmt.Errorf("http hop dial: %w", err) }
	if d.useTLS {
		host, _, _ := net.SplitHostPort(d.hop.Host)
		if host == "" { host = d.hop.Host }
		tlsConn := tls.Client(conn, &tls.Config{ServerName: host})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, fmt.Errorf("http hop tls: %w", err)
		}
		conn = tlsConn
	}
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: addr},
		Host:   addr,
		Header: http.Header{},
	}
	if u := d.hop.User; u != nil {
		pw, _ := u.Password()
		token := base64.StdEncoding.EncodeToString([]byte(u.Username() + ":" + pw))
		req.Header.Set("Proxy-Authorization", "Basic "+token)
	}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("http hop write CONNECT: %w", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("http hop read CONNECT response: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("http hop CONNECT %s: %s", addr, resp.Status)
	}
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, br: br}, nil
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.br.Read(p) }

// ---- SOCKS5 hop ----

type socks5HopDialer struct {
	hop   *url.URL
	inner proxy.ContextDialer
}

func (d *socks5HopDialer) DialContext(ctx context.Context, _, addr string) (net.Conn, error) {
	conn, err := d.inner.DialContext(ctx, "tcp", d.hop.Host)
	if err != nil { return nil, fmt.Errorf("socks5 hop dial: %w", err) }
	if dl, ok := ctx.Deadline(); ok { _ = conn.SetDeadline(dl) }
	if err := socks5Handshake(conn, d.hop.User); err != nil {
		conn.Close()
		return nil, fmt.Errorf("socks5 hop handshake: %w", err)
	}
	if err := socks5Connect(conn, addr); err != nil {
		conn.Close()
		return nil, fmt.Errorf("socks5 hop connect %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func socks5Handshake(c net.Conn, u *url.Userinfo) error {
	if u == nil {
		if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil { return err }
		var resp [2]byte
		if _, err := io.ReadFull(c, resp[:]); err != nil { return err }
		if resp[0] != 0x05 || resp[1] != 0x00 {
			return fmt.Errorf("socks5 no-auth refused: %v", resp)
		}
		return nil
	}
	if _, err := c.Write([]byte{0x05, 0x02, 0x00, 0x02}); err != nil { return err }
	var resp [2]byte
	if _, err := io.ReadFull(c, resp[:]); err != nil { return err }
	switch resp[1] {
	case 0x00:
		return nil
	case 0x02:
		user := u.Username()
		pw, _ := u.Password()
		if len(user) > 255 || len(pw) > 255 {
			return fmt.Errorf("socks5 username/password too long")
		}
		buf := []byte{0x01, byte(len(user))}
		buf = append(buf, user...)
		buf = append(buf, byte(len(pw)))
		buf = append(buf, pw...)
		if _, err := c.Write(buf); err != nil { return err }
		var ar [2]byte
		if _, err := io.ReadFull(c, ar[:]); err != nil { return err }
		if ar[1] != 0x00 { return fmt.Errorf("socks5 auth failed") }
		return nil
	}
	return fmt.Errorf("socks5 auth method unsupported: %d", resp[1])
}

func socks5Connect(c net.Conn, addr string) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil { return err }
	port, err := strconv.Atoi(portStr)
	if err != nil { return err }
	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			req = append(req, 0x01)
			req = append(req, v4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 { return fmt.Errorf("hostname too long") }
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	pb := make([]byte, 2)
	binary.BigEndian.PutUint16(pb, uint16(port))
	req = append(req, pb...)
	if _, err := c.Write(req); err != nil { return err }
	header := make([]byte, 4)
	if _, err := io.ReadFull(c, header); err != nil { return err }
	if header[1] != 0x00 { return fmt.Errorf("socks5 connect rep=%d", header[1]) }
	var skip int
	switch header[3] {
	case 0x01: skip = 4
	case 0x03:
		var ln [1]byte
		if _, err := io.ReadFull(c, ln[:]); err != nil { return err }
		skip = int(ln[0])
	case 0x04: skip = 16
	default: return fmt.Errorf("socks5 unknown atyp=%d", header[3])
	}
	skipBuf := make([]byte, skip+2)
	_, err = io.ReadFull(c, skipBuf)
	return err
}
```

- [ ] **Step 5: 跑测试通过**

```bash
cd backend
go test -tags=unit -run TestChainDialer ./internal/pkg/proxyutil/...
```

预期：所有 case PASS。

- [ ] **Step 6: commit**

```bash
git add backend/internal/pkg/proxyutil/chain_dialer.go \
        backend/internal/pkg/proxyutil/chain_dialer_test.go \
        backend/internal/pkg/proxyutil/chain_test_helpers.go
git commit -m "feat(proxyutil): 新增 ChainDialer 支持 4x4 协议链式跳板

实现 http/https/socks5/socks5h 任意组合的两跳 dialer：parent CONNECT/SOCKS5
到 exit；exit 再 CONNECT/SOCKS5 到目标。配套 mock SOCKS5/HTTP CONNECT 服务器
和 echo server，验证字节级穿透。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 4: `proxyutil.ConfigureTransportProxyChain` helper

**Files:**
- Modify: `backend/internal/pkg/proxyutil/dialer.go`
- Modify: `backend/internal/pkg/proxyutil/dialer_test.go`

- [ ] **Step 1: 写失败测试**

在 `backend/internal/pkg/proxyutil/dialer_test.go` 末尾追加：

```go
func TestConfigureTransportProxyChain_NilParentFallsBack(t *testing.T) {
	transport := &http.Transport{}
	exit, _ := url.Parse("http://exit.example.com:8080")
	err := ConfigureTransportProxyChain(transport, nil, exit)
	require.NoError(t, err)
	require.NotNil(t, transport.Proxy)
}

func TestConfigureTransportProxyChain_BothNilDirect(t *testing.T) {
	transport := &http.Transport{}
	err := ConfigureTransportProxyChain(transport, nil, nil)
	require.NoError(t, err)
	require.Nil(t, transport.Proxy)
	require.Nil(t, transport.DialContext)
}

func TestConfigureTransportProxyChain_BothSetUsesDialContext(t *testing.T) {
	transport := &http.Transport{}
	parent, _ := url.Parse("socks5://127.0.0.1:1080")
	exit, _ := url.Parse("socks5://127.0.0.1:1081")
	err := ConfigureTransportProxyChain(transport, parent, exit)
	require.NoError(t, err)
	require.Nil(t, transport.Proxy, "chain 启用时必须由 DialContext 接管")
	require.NotNil(t, transport.DialContext)
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
cd backend
go test -tags=unit -run TestConfigureTransportProxyChain ./internal/pkg/proxyutil/...
```

预期：编译失败 `ConfigureTransportProxyChain undefined`。

- [ ] **Step 3: 实现 helper**

`backend/internal/pkg/proxyutil/dialer.go` 末尾追加：

```go
// ConfigureTransportProxyChain 在 parent 非 nil 时把 transport 设为"经 parent 后再经 exit"
// 的链式 dialer；parent 为 nil 时退化为单跳 ConfigureTransportProxy。
func ConfigureTransportProxyChain(transport *http.Transport, parent, exit *url.URL) error {
	if parent == nil {
		return ConfigureTransportProxy(transport, exit)
	}
	if exit == nil {
		// 没有 exit 就只走 parent；本设计不暴露此分支，但保留以防误用
		return ConfigureTransportProxy(transport, parent)
	}
	dialer, err := ChainDialer(parent, exit)
	if err != nil {
		return err
	}
	transport.Proxy = nil
	transport.DialContext = dialer.DialContext
	return nil
}
```

- [ ] **Step 4: 跑测试通过 + 老用例不动**

```bash
cd backend
go test -tags=unit ./internal/pkg/proxyutil/...
```

预期：新增 3 条 PASS，原有 ConfigureTransportProxy_* 全 PASS。

- [ ] **Step 5: commit**

```bash
git add backend/internal/pkg/proxyutil/dialer.go backend/internal/pkg/proxyutil/dialer_test.go
git commit -m "feat(proxyutil): 新增 ConfigureTransportProxyChain helper

parent 非 nil 时切到 DialContext-based 链式 dialer；nil 时回落老路径。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 5: TLS 指纹 dialer 增加 `WithParentDialer` 选项

**Files:**
- Modify: `backend/internal/pkg/tlsfingerprint/dialer.go`
- Modify 或 Create: `backend/internal/pkg/tlsfingerprint/dialer_test.go`

- [ ] **Step 1: 看清现有 NewHTTPProxyDialer / NewSOCKS5ProxyDialer 签名**

```bash
grep -n "func NewHTTPProxyDialer\|func NewSOCKS5ProxyDialer\|net\.Dial" backend/internal/pkg/tlsfingerprint/dialer.go | head -30
```

记下两者目前如何拨向 exit（应该是 `net.Dial`）。下一步用 `inner ContextDialer` 替换它。

- [ ] **Step 2: 写失败测试（用 mock CONNECT 拦截 inner）**

`backend/internal/pkg/tlsfingerprint/dialer_test.go`：

```go
//go:build unit

package tlsfingerprint

import (
	"context"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/proxy"
)

type captureDialer struct {
	gotAddr string
	dial    func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (c *captureDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	c.gotAddr = addr
	return c.dial(ctx, network, addr)
}

func TestHTTPProxyDialer_WithParentDialer_UsesInnerForHopDial(t *testing.T) {
	hopHost := "exit.example.com:8080"
	hopURL, _ := url.Parse("http://" + hopHost)
	cap := &captureDialer{dial: func(ctx context.Context, _ string, _ string) (net.Conn, error) {
		return nil, context.DeadlineExceeded // 我们只关心 inner 是否被调用，不关心 dial 是否成功
	}}
	d := NewHTTPProxyDialer(nil, hopURL, WithParentDialer(cap))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _ = d.DialTLSContext(ctx, "tcp", "target.example.com:443")
	require.Equal(t, hopHost, cap.gotAddr, "inner dialer 必须被用来连 hop")
}

func TestSOCKS5ProxyDialer_WithParentDialer_UsesInnerForHopDial(t *testing.T) {
	hopHost := "exit.example.com:1080"
	hopURL, _ := url.Parse("socks5://" + hopHost)
	cap := &captureDialer{dial: func(ctx context.Context, _ string, _ string) (net.Conn, error) {
		return nil, context.DeadlineExceeded
	}}
	d := NewSOCKS5ProxyDialer(nil, hopURL, WithParentDialer(cap))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _ = d.DialTLSContext(ctx, "tcp", "target.example.com:443")
	require.Equal(t, hopHost, cap.gotAddr, "inner dialer 必须被用来连 hop")
}

var _ proxy.ContextDialer = (*captureDialer)(nil)
```

- [ ] **Step 3: 跑测试确认失败**

```bash
cd backend
go test -tags=unit -run TestHTTPProxyDialer_WithParentDialer ./internal/pkg/tlsfingerprint/...
go test -tags=unit -run TestSOCKS5ProxyDialer_WithParentDialer ./internal/pkg/tlsfingerprint/...
```

预期：编译失败 `WithParentDialer undefined` / 函数签名不接受 variadic options。

- [ ] **Step 4: 给两个 dialer 改造为 functional options**

`backend/internal/pkg/tlsfingerprint/dialer.go` 顶部加：

```go
import (
	"context"
	"net"

	"golang.org/x/net/proxy"
)

type DialerOption func(*dialerOpts)

type dialerOpts struct {
	parent proxy.ContextDialer
}

func WithParentDialer(d proxy.ContextDialer) DialerOption {
	return func(o *dialerOpts) { o.parent = d }
}

func resolveDialerOpts(opts []DialerOption) *dialerOpts {
	o := &dialerOpts{}
	for _, fn := range opts {
		fn(o)
	}
	if o.parent == nil {
		o.parent = &defaultNetDialer{}
	}
	return o
}

type defaultNetDialer struct{}

func (d *defaultNetDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, addr)
}
```

修改 `NewHTTPProxyDialer` 与 `NewSOCKS5ProxyDialer` 接受 `opts ...DialerOption`。在它们内部把原来 `net.Dial("tcp", hop.Host)` 处替换为 `d.opts.parent.DialContext(ctx, "tcp", hop.Host)`。
（不动其它 TLS 指纹 / 加密 / 写 SOCKS handshake 的代码。）

`HTTPProxyDialer` / `SOCKS5ProxyDialer` struct 上加 `opts *dialerOpts` 字段，构造时填入。

- [ ] **Step 5: 跑测试通过**

```bash
cd backend
go test -tags=unit ./internal/pkg/tlsfingerprint/...
```

预期：新增 2 条 PASS，原有 TLS-FP 用例（dialer/transport/builder 等）全 PASS。

- [ ] **Step 6: commit**

```bash
git add backend/internal/pkg/tlsfingerprint/dialer.go backend/internal/pkg/tlsfingerprint/dialer_test.go
git commit -m "feat(tlsfingerprint): HTTPProxyDialer / SOCKS5ProxyDialer 增加 WithParentDialer 选项

允许调用方传入自定义 ContextDialer 用于拨到 hop（出口代理）；为后续叠加翻墙
代理跳板（chain）做准备。原有 net.Dial 行为通过默认 dialer 保持不变。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 6: `HTTPUpstream` 接口加 `viaChain bool`（含全部测试桩同步）

> 这个 Task 改动非常机械但范围广。CI build 报 "does not implement interface" 就是漏改了某个 stub。

**Files:**
- Modify: `backend/internal/service/http_upstream_port.go`
- Modify: `backend/internal/repository/http_upstream.go`（仅签名，实现下个 Task 加 chain 逻辑）
- Modify: 全部 `httpUpstreamStub` / `queuedHTTPUpstreamStub` 测试桩

- [ ] **Step 1: 找出全部需要改签名的桩**

```bash
cd backend
grep -rn "func.*\(_ \*http\.Request,.*proxyURL.*string,.*accountID.*int64.*\) (\*http\.Response, error)" \
     internal/ | sort -u
```

预期至少看到下列文件：
- `internal/service/antigravity_gateway_service_test.go`（`httpUpstreamStub`、`queuedHTTPUpstreamStub`）
- `internal/service/antigravity_credits_overages_test.go`
- `internal/service/antigravity_rate_limit_test.go`
- `internal/service/account_test_service_openai_test.go`
- `internal/service/error_policy_integration_test.go`
- `internal/service/gateway_anthropic_apikey_passthrough_test.go`
- `internal/service/gemini_messages_compat_service_test.go`

记录全表，下面要逐个改。

- [ ] **Step 2: 改接口签名**

`backend/internal/service/http_upstream_port.go` 替换为：

```go
package service

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
)

// HTTPUpstream 上游 HTTP 请求接口
// viaChain=true 表示当全局翻墙代理启用时此请求经链式跳板；false 始终直连出口。
type HTTPUpstream interface {
	Do(req *http.Request, proxyURL string, viaChain bool, accountID int64, accountConcurrency int) (*http.Response, error)
	DoWithTLS(req *http.Request, proxyURL string, viaChain bool, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error)
}
```

- [ ] **Step 3: 改 repo 实现签名（暂不接 chain 逻辑）**

`backend/internal/repository/http_upstream.go`：

把 `Do(req, proxyURL string, accountID int64, accountConcurrency int)` 改成 `Do(req, proxyURL string, viaChain bool, accountID int64, accountConcurrency int)`。`DoWithTLS` 同理在 `accountConcurrency` 之前加 `viaChain bool`。

参数当前不使用，加 `_ = viaChain` 保持兼容；下一个 Task 会接入。

- [ ] **Step 4: 跑构建确认所有调用方/桩报错**

```bash
cd backend
go build ./...
```

预期一片 "does not implement HTTPUpstream" 与 "too many arguments to Do"。把每个文件的报错记下来。

- [ ] **Step 5: 改全部测试桩**

针对 Step 1 列出的每个 `httpUpstreamStub` 与 `queuedHTTPUpstreamStub`，把 `Do` / `DoWithTLS` 的签名加 `viaChain bool`：

例：`backend/internal/service/antigravity_gateway_service_test.go`

```go
// 原
func (s *httpUpstreamStub) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return s.resp, s.err
}
// 新
func (s *httpUpstreamStub) Do(_ *http.Request, _ string, _ bool, _ int64, _ int) (*http.Response, error) {
	return s.resp, s.err
}
// DoWithTLS 同理
func (s *httpUpstreamStub) DoWithTLS(_ *http.Request, _ string, _ bool, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return s.resp, s.err
}
```

`queuedHTTPUpstreamStub` 同样加 `viaChain` 参数；DoWithTLS 内部调 `s.Do(req, proxyURL, viaChain, accountID, concurrency)`。

逐文件改完后：

```bash
cd backend
go build ./...
```

- [ ] **Step 6: 改全部业务调用方**

业务层调用 `httpUpstream.Do/DoWithTLS` 处一律插入 `viaChain` 实参（具体规则在 Task 8）。本 Task 先**最小**修改：所有处先填 `false`，让构建通过。下个 Task 再统一替换为 `account.Proxy != nil && account.Proxy.ViaChain`。

```bash
cd backend
grep -rn "\.httpUpstream\.Do\(\|\.httpUpstream\.DoWithTLS\(\|httpUpstream\.Do(\|httpUpstream\.DoWithTLS(" internal/ | grep -v _test.go | sort -u
```

逐个文件，把：

```go
s.httpUpstream.Do(req, proxyURL, accountID, accountConcurrency)
```

改成：

```go
s.httpUpstream.Do(req, proxyURL, false, accountID, accountConcurrency)
```

`DoWithTLS` 同理在 `accountConcurrency` 之前加 `false`。**保持注释 `// TODO(chain): wire viaChain after Task 8 mechanical pass`** 在每个修改点附近，方便下一 Task 找。

- [ ] **Step 7: 编译通过**

```bash
cd backend
go build ./...
go test -tags=unit ./...
```

预期：build 干净；所有现有单测继续 PASS（行为未变，参数被 ignore）。

- [ ] **Step 8: commit**

```bash
git add -u backend/internal/service/http_upstream_port.go \
            backend/internal/repository/http_upstream.go \
            backend/internal/service/ backend/internal/handler/ backend/internal/pkg/
git commit -m "refactor(httpUpstream): Do/DoWithTLS 接口签名增加 viaChain 参数

为后续接入翻墙代理链式跳板做准备：所有调用方与测试桩同步改签名，本提交内
viaChain 一律 false，不影响现有行为。下一提交（Task 7）会把缓存键和 dial
路径接上；再下一提交（Task 8）把 viaChain 实参从 account.Proxy.ViaChain 推过来。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 7: `http_upstream.go` 实际接入 chain（chainKey + dialer 切换 + cache 失效）

**Files:**
- Modify: `backend/internal/repository/http_upstream.go`
- Create: `backend/internal/repository/http_upstream_chain_test.go`
- Modify: `backend/cmd/server/wire.go`（让 httpUpstream 拿到 SettingService）

> 现状：`httpUpstreamService` 持 `cfg *config.Config` 不持 SettingService。我们通过新增 `chainProxyResolver` 函数指针注入，而不是把 SettingService 全部塞进 repo（避免循环依赖）。

- [ ] **Step 1: 写失败的接入回归测试**

`backend/internal/repository/http_upstream_chain_test.go`：

```go
//go:build unit

package repository

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestHTTPUpstream_ChainKeyDifferentiates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := &config.Config{}
	u := NewHTTPUpstream(cfg).(*httpUpstreamService)

	chainURL, _ := url.Parse("socks5://127.0.0.1:1080")
	var enabled atomic.Bool
	enabled.Store(true)
	u.chainResolver = func(_ context.Context) *service.ChainProxyConfig {
		if enabled.Load() {
			return &service.ChainProxyConfig{
				Enabled: true, ParsedURL: chainURL, FpHash: "fp-1",
			}
		}
		return &service.ChainProxyConfig{}
	}

	// viaChain=false 时，chainKey 必须为 ""，可以与 viaChain=true 的客户端共存于不同缓存条目
	req1, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, _ = u.Do(req1, "http://exit:8080", false, 1, 0)
	req2, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, _ = u.Do(req2, "http://exit:8080", true, 1, 0)

	keys := u.snapshotCacheKeys()
	require.Len(t, keys, 2, "viaChain 真假应在不同缓存条目中")
}

func TestHTTPUpstream_ChainConfigChangeEvictsTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := &config.Config{}
	u := NewHTTPUpstream(cfg).(*httpUpstreamService)

	chainURL1, _ := url.Parse("socks5://127.0.0.1:1080")
	chainURL2, _ := url.Parse("socks5://127.0.0.1:1090")
	var current atomic.Pointer[service.ChainProxyConfig]
	current.Store(&service.ChainProxyConfig{Enabled: true, ParsedURL: chainURL1, FpHash: "fp-1"})
	u.chainResolver = func(_ context.Context) *service.ChainProxyConfig { return current.Load() }

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, _ = u.Do(req, "http://exit:8080", true, 1, 0)
	keysBefore := u.snapshotCacheKeys()

	// 切换 chain 配置后，下次 Do 应得到新缓存键
	current.Store(&service.ChainProxyConfig{Enabled: true, ParsedURL: chainURL2, FpHash: "fp-2"})
	req2, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, _ = u.Do(req2, "http://exit:8080", true, 1, 0)
	keysAfter := u.snapshotCacheKeys()

	require.NotEqual(t, keysBefore, keysAfter, "chain 配置切换后缓存键必须变化")
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
cd backend
go test -tags=unit -run TestHTTPUpstream_Chain ./internal/repository/...
```

预期：编译失败 `chainResolver`、`snapshotCacheKeys` 未定义。

- [ ] **Step 3: 在 httpUpstreamService 上加 chainResolver 字段 + snapshotCacheKeys**

`backend/internal/repository/http_upstream.go`：

```go
type httpUpstreamService struct {
	cfg           *config.Config
	mu            sync.RWMutex
	clients       map[string]*upstreamClientEntry
	chainResolver func(ctx context.Context) *service.ChainProxyConfig
}

func (s *httpUpstreamService) snapshotCacheKeys() []string {
	s.mu.RLock(); defer s.mu.RUnlock()
	out := make([]string, 0, len(s.clients))
	for k := range s.clients { out = append(out, k) }
	return out
}
```

`NewHTTPUpstream` 同步加可选注入；为不破坏 wire 现状，提供 setter：

```go
func (s *httpUpstreamService) SetChainResolver(fn func(ctx context.Context) *service.ChainProxyConfig) {
	s.chainResolver = fn
}
```

- [ ] **Step 4: 缓存键带上 chainKey**

把 `buildCacheKey(isolation, proxyKey, accountID)` 调用处全部改成 `buildCacheKey(isolation, proxyKey, chainKey, accountID)`。

`buildCacheKey` 函数签名相应增加参数：

```go
func buildCacheKey(isolation, proxyKey, chainKey string, accountID int64) string {
	if chainKey == "" {
		return fmt.Sprintf("%s:%s:%d", isolation, proxyKey, accountID)
	}
	return fmt.Sprintf("%s:%s|chain:%s:%d", isolation, proxyKey, chainKey, accountID)
}
```

并在 `upstreamClientEntry` struct 上加 `chainKey string` 字段。`shouldReuseEntry` 加：

```go
if entry.chainKey != chainKey { return false }
```

- [ ] **Step 5: 实现 chainKey 解析 + chain dialer 接入**

在 `getClientEntry` 与 `getClientEntryWithTLS` 顶部读 chain 配置：

```go
func (s *httpUpstreamService) resolveChainURL(ctx context.Context, viaChain bool) (*url.URL, string) {
	if !viaChain || s.chainResolver == nil { return nil, "" }
	cfg := s.chainResolver(ctx)
	if cfg == nil || !cfg.Enabled || cfg.ParsedURL == nil { return nil, "" }
	return cfg.ParsedURL, cfg.FpHash
}
```

把 `Do` / `DoWithTLS` 内部调用改成：

```go
func (s *httpUpstreamService) Do(req *http.Request, proxyURL string, viaChain bool, accountID int64, accountConcurrency int) (*http.Response, error) {
	if err := s.validateRequestHost(req); err != nil { return nil, err }
	chainURL, chainKey := s.resolveChainURL(req.Context(), viaChain)
	entry, err := s.acquireClient(proxyURL, chainURL, chainKey, accountID, accountConcurrency)
	if err != nil { return nil, err }
	// ... 原有 entry.client.Do(req) 逻辑保持不变
}
```

`acquireClient` / `getClientEntry` 增加 `chainURL *url.URL, chainKey string` 形参，把 `chainURL` 用于 `buildUpstreamTransport` 调用：

```go
transport, err := buildUpstreamTransport(settings, parsedProxy)
// ↓
transport, err := buildUpstreamTransportChain(settings, chainURL, parsedProxy)
```

`buildUpstreamTransportChain`（新函数）：

```go
func buildUpstreamTransportChain(settings poolSettings, chainURL, exitURL *url.URL) (*http.Transport, error) {
	transport := &http.Transport{
		MaxIdleConns:          settings.maxIdleConns,
		MaxIdleConnsPerHost:   settings.maxIdleConnsPerHost,
		MaxConnsPerHost:       settings.maxConnsPerHost,
		IdleConnTimeout:       settings.idleConnTimeout,
		ResponseHeaderTimeout: settings.responseHeaderTimeout,
	}
	if err := proxyutil.ConfigureTransportProxyChain(transport, chainURL, exitURL); err != nil {
		return nil, err
	}
	return transport, nil
}
```

`buildUpstreamTransportWithTLSFingerprint` 同理增加 `chainURL` 参数；当 `chainURL != nil` 时构造一个 `proxyutil.ChainDialer(chainURL, exitURL_only_to_hop)` 风格的 inner，用 `tlsfingerprint.WithParentDialer(...)` 注入到 TLS-FP dialer。具体：

```go
func buildUpstreamTransportWithTLSFingerprint(
	settings poolSettings, chainURL, exitURL *url.URL, profile *tlsfingerprint.Profile,
) (*http.Transport, error) {
	// ... 原代码保留
	if chainURL != nil && exitURL != nil {
		// 让 TLS-FP dialer 通过 chainURL 拨向 exitURL 的 host:port，再做 utls 握手
		var parent proxy.ContextDialer
		var err error
		switch strings.ToLower(chainURL.Scheme) {
		case "socks5", "socks5h":
			parent, err = proxyutil.MakeSOCKS5ContextDialer(chainURL)
		case "http", "https":
			parent, err = proxyutil.MakeHTTPConnectContextDialer(chainURL)
		}
		if err != nil { return nil, err }
		switch strings.ToLower(exitURL.Scheme) {
		case "socks5", "socks5h":
			d := tlsfingerprint.NewSOCKS5ProxyDialer(profile, exitURL, tlsfingerprint.WithParentDialer(parent))
			transport.DialTLSContext = d.DialTLSContext
		case "http", "https":
			d := tlsfingerprint.NewHTTPProxyDialer(profile, exitURL, tlsfingerprint.WithParentDialer(parent))
			transport.DialTLSContext = d.DialTLSContext
		}
		return transport, nil
	}
	// ... 老路径保持
}
```

并在 `proxyutil` 暴露两个 helper（`backend/internal/pkg/proxyutil/dialer.go`）：

```go
func MakeSOCKS5ContextDialer(u *url.URL) (proxy.ContextDialer, error) {
	d, err := proxy.FromURL(u, proxy.Direct)
	if err != nil { return nil, err }
	cd, ok := d.(proxy.ContextDialer)
	if !ok {
		return contextDialerFunc(func(_ context.Context, network, addr string) (net.Conn, error) {
			return d.Dial(network, addr)
		}), nil
	}
	return cd, nil
}

func MakeHTTPConnectContextDialer(u *url.URL) (proxy.ContextDialer, error) {
	return makeHopDialer(u, &netDialerCtx{})
}

type contextDialerFunc func(ctx context.Context, network, addr string) (net.Conn, error)
func (f contextDialerFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}
```

- [ ] **Step 6: wire 注入 chainResolver**

`backend/cmd/server/wire.go` 在 httpUpstream 构造之后插入：

```go
// 让 httpUpstream 能读取翻墙代理配置
if s, ok := httpUpstream.(*repository.HTTPUpstreamService); ok {
	s.SetChainResolver(func(ctx context.Context) *service.ChainProxyConfig {
		cfg, _ := settingService.GetChainProxy(ctx)
		return cfg
	})
}
```

如果 wire 是按 ProviderSet 编排，把上面这段写到 `provideHTTPUpstreamWithChain(httpUpstream service.HTTPUpstream, settingService *service.SettingService) service.HTTPUpstream` 这种 provider 里，让 wire 自动调。

由于 `httpUpstreamService` 是非导出，需要把它导出名为 `HTTPUpstreamService`，或在 NewHTTPUpstream 返回值上同时返回 setter 函数。**推荐做法**：把构造函数改成返回 `*HTTPUpstreamService`（重命名），实现接口；wire 端拿具体类型调 setter。

随后：

```bash
cd backend
go generate ./cmd/server
```

- [ ] **Step 7: settings 失效时通知 chain 缓存清理**

确认 Task 2 Step 5 已经把 `s.InvalidateChainProxyCache()` 挂在 settings 更新链路上。这里不需要再改。

- [ ] **Step 8: 跑测试通过**

```bash
cd backend
go test -tags=unit -run TestHTTPUpstream_Chain ./internal/repository/...
go test -tags=unit ./...
```

预期：新增 2 条 PASS；原有用例全 PASS。

- [ ] **Step 9: commit**

```bash
git add -u backend/internal/repository/http_upstream.go \
            backend/internal/repository/http_upstream_chain_test.go \
            backend/internal/pkg/proxyutil/dialer.go \
            backend/internal/pkg/tlsfingerprint/dialer.go \
            backend/cmd/server/wire.go backend/cmd/server/wire_gen.go
git commit -m "feat(httpUpstream): 接入翻墙代理链式跳板（chainKey + chain dialer + TLS-FP 兼容）

httpUpstream 通过 chainResolver 拿到全局翻墙代理配置；缓存键加 chainKey
维度，避免链路切换时复用旧 transport。TLS 指纹路径通过 WithParentDialer
组合 chain 与 exit 两跳，保留 utls 握手能力。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 8: 调用方 mechanical pass（把 viaChain 实参从 `account.Proxy.ViaChain` 推过去）

> 把 Task 6 留下的所有 `false` 占位换成真实的 `viaChain := proxy != nil && proxy.ViaChain`。

**Files (按 grep 结果列出，每个文件单独提交，便于 review)：**
- `backend/internal/service/gateway_service.go`（多处）
- `backend/internal/service/gateway_forward_as_responses.go`
- `backend/internal/service/gateway_forward_as_chat_completions.go`
- `backend/internal/service/gateway_websearch_emulation.go`
- `backend/internal/service/openai_gateway_service.go`
- `backend/internal/service/openai_gateway_messages.go`
- `backend/internal/service/openai_gateway_chat_completions.go`
- `backend/internal/service/openai_gateway_chat_completions_raw.go`
- `backend/internal/service/openai_apikey_responses_probe.go`
- `backend/internal/service/antigravity_gateway_service.go`
- `backend/internal/service/gemini_messages_compat_service.go`
- `backend/internal/service/gemini_oauth_service.go`
- `backend/internal/service/gemini_token_provider.go`
- `backend/internal/service/oauth_service.go`
- `backend/internal/service/antigravity_oauth_service.go`
- `backend/internal/service/account_test_service.go`
- `backend/internal/service/account_usage_service.go`
- `backend/internal/service/vertex_service_account.go`
- `backend/internal/service/admin_service.go`（TestProxy / CheckProxyQuality 路径）
- `backend/internal/handler/admin/openai_oauth_handler.go`
- `backend/internal/pkg/websearch/manager.go`（看暴露层）
- `backend/internal/pkg/antigravity/client.go`（看暴露层）

- [ ] **Step 1: 准备 viaChain 计算辅助函数**

在 `backend/internal/service/proxy.go` 末尾追加：

```go
// ViaChainOf 返回出口代理是否参与全局翻墙跳板；nil 安全。
func ViaChainOf(p *Proxy) bool {
	return p != nil && p.ViaChain
}
```

- [ ] **Step 2: 逐文件替换 `false` 占位**

对每个上面列出的文件，用以下规则之一替换 `// TODO(chain)` 占位附近：

**A. 调用点附近能拿到 `account.Proxy`**：

```go
// 原（Task 6 落下的占位）
proxyURL := ""
if account.Proxy != nil { proxyURL = account.Proxy.URL() }
resp, err := s.httpUpstream.Do(req, proxyURL, false /* TODO(chain) */, accountID, accountConcurrency)

// 新
proxyURL := ""
if account.Proxy != nil { proxyURL = account.Proxy.URL() }
resp, err := s.httpUpstream.Do(req, proxyURL, service.ViaChainOf(account.Proxy), accountID, accountConcurrency)
```

**B. 调用点拿到的是 `proxy *service.Proxy`**（OAuth / 探活 / vertex 等）：

```go
// 原
proxyURL := ""
if proxy != nil { proxyURL = proxy.URL() }
resp, err := s.httpUpstream.Do(req, proxyURL, false /* TODO(chain) */, accountID, accountConcurrency)

// 新
proxyURL := ""
if proxy != nil { proxyURL = proxy.URL() }
resp, err := s.httpUpstream.Do(req, proxyURL, service.ViaChainOf(proxy), accountID, accountConcurrency)
```

**C. `pkg/websearch/manager.go` / `pkg/antigravity/client.go` 已经接收 `proxyURL string` 而非 `*Proxy`** — 给入参再加 `viaChain bool`，调用方层（service 层）按 A/B 计算后传入。

- [ ] **Step 3: 边改边跑构建**

```bash
cd backend
go build ./...
```

每改完一个文件就跑一次 build，避免错误堆叠。

- [ ] **Step 4: 单测回归**

```bash
cd backend
go test -tags=unit ./...
```

预期：现有 stub 已经在 Task 6 改全签名，不接 chain 行为变化；用例全 PASS。

- [ ] **Step 5: commit（按文件分组提交）**

为方便 review，按"网关""OAuth""websearch""admin/test"分 4-5 个 commit。示例：

```bash
git add backend/internal/service/gateway_service.go \
        backend/internal/service/gateway_forward_as_*.go \
        backend/internal/service/gateway_websearch_emulation.go \
        backend/internal/service/openai_gateway_*.go \
        backend/internal/service/openai_apikey_responses_probe.go \
        backend/internal/service/antigravity_gateway_service.go \
        backend/internal/service/gemini_messages_compat_service.go \
        backend/internal/service/proxy.go
git commit -m "feat(gateway): 转发路径推送 viaChain 到 httpUpstream

按账号出口代理的 ViaChain 字段决定本次请求是否走翻墙跳板。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

```bash
git add backend/internal/service/oauth_service.go \
        backend/internal/service/gemini_oauth_service.go \
        backend/internal/service/gemini_token_provider.go \
        backend/internal/service/antigravity_oauth_service.go \
        backend/internal/handler/admin/openai_oauth_handler.go
git commit -m "feat(oauth): OAuth/Token 刷新路径推送 viaChain"
```

```bash
git add backend/internal/service/account_test_service.go \
        backend/internal/service/account_usage_service.go \
        backend/internal/service/vertex_service_account.go \
        backend/internal/service/admin_service.go
git commit -m "feat(account): 探活/用量/Vertex 路径推送 viaChain"
```

```bash
git add backend/internal/pkg/websearch/manager.go \
        backend/internal/pkg/antigravity/client.go
git commit -m "feat(pkg): websearch/antigravity 暴露层增加 viaChain 入参"
```

---

## Task 9: 出口代理 CRUD 接入 `via_chain`（handler + service input + DTO + mappers）

**Files:**
- Modify: `backend/internal/handler/admin/proxy_handler.go`
- Modify: `backend/internal/service/admin_service.go`（CreateProxyInput / UpdateProxyInput）
- Modify: `backend/internal/handler/dto/types.go`
- Modify: `backend/internal/handler/dto/mappers.go`
- Modify: `backend/internal/handler/admin/proxy_data.go`（如导入导出走它）
- Modify 或 Create: `backend/internal/handler/admin/proxy_handler_test.go`

- [ ] **Step 1: 写失败的 handler 测试**

`backend/internal/handler/admin/proxy_handler_test.go`（如已存在，append；否则新建）：

```go
//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestProxyHandler_Create_DefaultsViaChainFromGlobal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &adminServiceStubChainAware{globalChainEnabled: true}
	h := NewProxyHandler(stub)

	r := gin.New()
	r.POST("/admin/proxies", h.Create)
	body := []byte(`{"name":"p1","protocol":"http","host":"127.0.0.1","port":8080}`)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/admin/proxies", bytes.NewReader(body))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.True(t, stub.lastCreate.ViaChain, "全局 chain enabled 时新代理默认 ViaChain=true")
}

func TestProxyHandler_Create_RespectsExplicitViaChainFalse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &adminServiceStubChainAware{globalChainEnabled: true}
	h := NewProxyHandler(stub)

	r := gin.New()
	r.POST("/admin/proxies", h.Create)
	body := []byte(`{"name":"p1","protocol":"http","host":"127.0.0.1","port":8080,"via_chain":false}`)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/admin/proxies", bytes.NewReader(body))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.False(t, stub.lastCreate.ViaChain)
}

func TestProxyHandler_BatchCreate_AppliesViaChainToAllItems(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &adminServiceStubChainAware{globalChainEnabled: false}
	h := NewProxyHandler(stub)

	r := gin.New()
	r.POST("/admin/proxies/batch", h.BatchCreate)
	body, _ := json.Marshal(map[string]any{
		"proxies": []map[string]any{
			{"protocol": "http", "host": "1.1.1.1", "port": 80, "via_chain": true},
			{"protocol": "http", "host": "1.1.1.2", "port": 80, "via_chain": true},
		},
	})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/admin/proxies/batch", bytes.NewReader(body))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, stub.allCreates, 2)
	require.True(t, stub.allCreates[0].ViaChain)
	require.True(t, stub.allCreates[1].ViaChain)
}

// minimal stub
type adminServiceStubChainAware struct {
	service.AdminService
	globalChainEnabled bool
	lastCreate         *service.CreateProxyInput
	allCreates         []*service.CreateProxyInput
}

func (s *adminServiceStubChainAware) GetChainProxyEnabled(_ context.Context) bool { return s.globalChainEnabled }
func (s *adminServiceStubChainAware) CreateProxy(_ context.Context, in *service.CreateProxyInput) (*service.Proxy, error) {
	s.lastCreate = in
	s.allCreates = append(s.allCreates, in)
	return &service.Proxy{ID: int64(len(s.allCreates)), Name: in.Name, ViaChain: in.ViaChain}, nil
}
func (s *adminServiceStubChainAware) CheckProxyExists(_ context.Context, _ string, _ int, _, _ string) (bool, error) {
	return false, nil
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
cd backend
go test -tags=unit -run TestProxyHandler_(Create|BatchCreate) ./internal/handler/admin/...
```

预期：编译失败 `via_chain` 字段不存在 / `service.CreateProxyInput.ViaChain` 未定义 / `GetChainProxyEnabled` 未定义。

- [ ] **Step 3: service 层 Create/Update Input 加 ViaChain**

`backend/internal/service/admin_service.go` 找到 `CreateProxyInput` / `UpdateProxyInput`：

```go
type CreateProxyInput struct {
	Name     string
	Protocol string
	Host     string
	Port     int
	Username string
	Password string
	ViaChain *bool // nil = 取全局默认
}

type UpdateProxyInput struct {
	// ... 原字段
	ViaChain *bool
}
```

`AdminService.CreateProxy` 实现里加默认推断：

```go
func (s *adminService) CreateProxy(ctx context.Context, in *CreateProxyInput) (*Proxy, error) {
	via := true
	if in.ViaChain != nil {
		via = *in.ViaChain
	} else if cfg, _ := s.settingService.GetChainProxy(ctx); cfg != nil {
		via = cfg.Enabled
	}
	// 用 via 写入 proxy
	p := &Proxy{
		Name: in.Name, Protocol: in.Protocol, Host: in.Host, Port: in.Port,
		Username: in.Username, Password: in.Password, ViaChain: via, Status: StatusActive,
	}
	return p, s.proxyRepo.Create(ctx, p)
}
```

`UpdateProxy` 同理：`if in.ViaChain != nil { p.ViaChain = *in.ViaChain }`。

- [ ] **Step 4: AdminService 暴露 GetChainProxyEnabled**

仍在 `admin_service.go` interface 上加：

```go
GetChainProxyEnabled(ctx context.Context) bool
```

实现：

```go
func (s *adminService) GetChainProxyEnabled(ctx context.Context) bool {
	cfg, _ := s.settingService.GetChainProxy(ctx)
	return cfg != nil && cfg.Enabled
}
```

handler 端使用，避免 handler 直接依赖 SettingService。

- [ ] **Step 5: handler 请求结构 + 透传**

`backend/internal/handler/admin/proxy_handler.go`：

```go
type CreateProxyRequest struct {
	Name     string `json:"name" binding:"required"`
	Protocol string `json:"protocol" binding:"required,oneof=http https socks5 socks5h"`
	Host     string `json:"host" binding:"required"`
	Port     int    `json:"port" binding:"required,min=1,max=65535"`
	Username string `json:"username"`
	Password string `json:"password"`
	ViaChain *bool  `json:"via_chain"`
}

type UpdateProxyRequest struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol" binding:"omitempty,oneof=http https socks5 socks5h"`
	Host     string `json:"host"`
	Port     int    `json:"port" binding:"omitempty,min=1,max=65535"`
	Username string `json:"username"`
	Password string `json:"password"`
	Status   string `json:"status" binding:"omitempty,oneof=active inactive"`
	ViaChain *bool  `json:"via_chain"`
}

type BatchCreateProxyItem struct {
	Protocol string `json:"protocol" binding:"required,oneof=http https socks5 socks5h"`
	Host     string `json:"host" binding:"required"`
	Port     int    `json:"port" binding:"required,min=1,max=65535"`
	Username string `json:"username"`
	Password string `json:"password"`
	ViaChain *bool  `json:"via_chain"`
}
```

`Create` / `Update` / `BatchCreate` 在构造 `service.CreateProxyInput` / `UpdateProxyInput` 时把 `ViaChain` 透传。

- [ ] **Step 6: DTO + mapper 加 via_chain**

`backend/internal/handler/dto/types.go` `Proxy`：

```go
type Proxy struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Protocol  string    `json:"protocol"`
	Host      string    `json:"host"`
	Port      int       `json:"port"`
	Username  string    `json:"username"`
	Password  string    `json:"-"`
	Status    string    `json:"status"`
	ViaChain  bool      `json:"via_chain"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
```

`backend/internal/handler/dto/mappers.go` `ProxyFromServiceAdmin` 等转换函数加 `ViaChain: p.ViaChain`。

- [ ] **Step 7: 跑测试通过**

```bash
cd backend
go test -tags=unit -run TestProxyHandler_(Create|BatchCreate) ./internal/handler/admin/...
go test -tags=unit ./...
```

- [ ] **Step 8: commit**

```bash
git add backend/internal/handler/admin/proxy_handler.go \
        backend/internal/handler/admin/proxy_handler_test.go \
        backend/internal/service/admin_service.go \
        backend/internal/handler/dto/types.go \
        backend/internal/handler/dto/mappers.go
git commit -m "feat(proxy): 出口代理 CRUD 接入 via_chain 字段

CreateProxyRequest / UpdateProxyRequest / BatchCreateProxyItem 均增加可选
via_chain；nil 时服务端取当前全局翻墙代理 enabled 作为兜底默认；DTO 与
mapper 增加 via_chain 输出供前端展示。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 10: 翻墙代理配置端点（GET / PUT / POST test）+ 路由 + wire

**Files:**
- Create: `backend/internal/handler/admin/chain_proxy_handler.go`
- Create: `backend/internal/handler/admin/chain_proxy_handler_test.go`
- Modify: `backend/internal/server/routes/admin.go`
- Modify: `backend/cmd/server/wire.go`
- Modify: `backend/cmd/server/wire_gen.go`（重生成）

- [ ] **Step 1: 写失败的端点测试**

`backend/internal/handler/admin/chain_proxy_handler_test.go`：

```go
//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeChainSetting struct {
	cfg     service.ChainProxyConfig
	updated map[string]string
}

func (f *fakeChainSetting) GetChainProxy(_ context.Context) (*service.ChainProxyConfig, error) {
	c := f.cfg
	return &c, nil
}
func (f *fakeChainSetting) UpsertChainProxy(_ context.Context, in service.ChainProxyConfig, clearPassword bool) error {
	f.cfg = in
	f.updated = map[string]string{"updated": "yes"}
	return nil
}
func (f *fakeChainSetting) InvalidateChainProxyCache() {}

func TestChainProxyHandler_GET_HidesPassword(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stg := &fakeChainSetting{cfg: service.ChainProxyConfig{
		Enabled: true, Protocol: "socks5", Host: "127.0.0.1", Port: 7890, Password: "secret",
	}}
	h := NewChainProxyHandler(stg, nil)
	r := gin.New()
	r.GET("/admin/proxies/chain", h.Get)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/admin/proxies/chain", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	require.NotContains(t, body, "secret", "GET 必须不回显明文 password")
	require.Contains(t, body, `"has_password":true`)
}

func TestChainProxyHandler_PUT_RejectsIncomplete(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stg := &fakeChainSetting{}
	h := NewChainProxyHandler(stg, nil)
	r := gin.New()
	r.PUT("/admin/proxies/chain", h.Update)

	body, _ := json.Marshal(map[string]any{"enabled": true, "protocol": "socks5"})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPut, "/admin/proxies/chain", bytes.NewReader(body))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
}

func TestChainProxyHandler_PUT_PasswordTriState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stg := &fakeChainSetting{cfg: service.ChainProxyConfig{
		Enabled: true, Protocol: "socks5", Host: "127.0.0.1", Port: 7890, Password: "old",
	}}
	h := NewChainProxyHandler(stg, nil)
	r := gin.New()
	r.PUT("/admin/proxies/chain", h.Update)

	tests := []struct {
		name string
		body string
		want string
	}{
		{"omit", `{"enabled":true,"protocol":"socks5","host":"127.0.0.1","port":7890}`, "old"},
		{"clear_flag", `{"enabled":true,"protocol":"socks5","host":"127.0.0.1","port":7890,"clear_password":true}`, ""},
		{"set", `{"enabled":true,"protocol":"socks5","host":"127.0.0.1","port":7890,"password":"new"}`, "new"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stg.cfg.Password = "old" // reset
			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodPut, "/admin/proxies/chain", bytes.NewBufferString(tc.body))
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, tc.want, stg.cfg.Password)
		})
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
cd backend
go test -tags=unit -run TestChainProxyHandler ./internal/handler/admin/...
```

预期：编译失败 `NewChainProxyHandler` / `service.ChainProxyConfig` 未导出 / `UpsertChainProxy` 未定义。

- [ ] **Step 3: 在 SettingService 增加 UpsertChainProxy 写入路径**

在 `backend/internal/service/chain_proxy_setting.go` 末尾追加：

```go
// UpsertChainProxy 写入翻墙代理配置；clearPassword=true 时显式清空 password。
// in.Password 非空字符串覆盖；空字符串 + clearPassword=false 表示"不修改"。
func (s *SettingService) UpsertChainProxy(ctx context.Context, in ChainProxyConfig, clearPassword bool) error {
	if in.Enabled {
		if in.Protocol == "" || in.Host == "" || in.Port <= 0 {
			return infraerrors.BadRequest("CHAIN_PROXY_INCOMPLETE", "chain proxy enabled but missing protocol/host/port")
		}
	}
	updates := map[string]string{
		SettingKeyChainProxyEnabled:  strconv.FormatBool(in.Enabled),
		SettingKeyChainProxyProtocol: in.Protocol,
		SettingKeyChainProxyHost:     in.Host,
		SettingKeyChainProxyPort:     strconv.Itoa(in.Port),
		SettingKeyChainProxyUsername: in.Username,
	}
	switch {
	case clearPassword:
		updates[SettingKeyChainProxyPassword] = ""
	case in.Password != "":
		updates[SettingKeyChainProxyPassword] = in.Password
	}
	if err := s.settingRepo.SetMultiple(ctx, updates); err != nil {
		return err
	}
	s.InvalidateChainProxyCache()
	return nil
}
```

- [ ] **Step 4: 实现 handler**

`backend/internal/handler/admin/chain_proxy_handler.go`：

```go
package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

type ChainProxySettingPort interface {
	GetChainProxy(ctx context.Context) (*service.ChainProxyConfig, error)
	UpsertChainProxy(ctx context.Context, in service.ChainProxyConfig, clearPassword bool) error
	InvalidateChainProxyCache()
}

type ChainProxyHandler struct {
	settings     ChainProxySettingPort
	httpUpstream service.HTTPUpstream
}

func NewChainProxyHandler(s ChainProxySettingPort, u service.HTTPUpstream) *ChainProxyHandler {
	return &ChainProxyHandler{settings: s, httpUpstream: u}
}

type chainProxyDTO struct {
	Enabled     bool   `json:"enabled"`
	Protocol    string `json:"protocol"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	HasPassword bool   `json:"has_password"`
}

type chainProxyUpdateRequest struct {
	Enabled       bool    `json:"enabled"`
	Protocol      string  `json:"protocol" binding:"omitempty,oneof=http https socks5 socks5h"`
	Host          string  `json:"host"`
	Port          int    `json:"port" binding:"omitempty,min=1,max=65535"`
	Username      string  `json:"username"`
	Password      *string `json:"password"`
	ClearPassword bool    `json:"clear_password"`
}

type chainProxyTestRequest struct {
	Enabled  *bool   `json:"enabled"`
	Protocol string  `json:"protocol"`
	Host     string  `json:"host"`
	Port     int     `json:"port"`
	Username string  `json:"username"`
	Password *string `json:"password"`
}

type chainProxyTestResponse struct {
	Success   bool   `json:"success"`
	Message   string `json:"message"`
	LatencyMs int64  `json:"latency_ms"`
	IPAddress string `json:"ip_address,omitempty"`
}

func (h *ChainProxyHandler) Get(c *gin.Context) {
	cfg, err := h.settings.GetChainProxy(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, chainProxyDTO{
		Enabled:     cfg.Enabled,
		Protocol:    cfg.Protocol,
		Host:        cfg.Host,
		Port:        cfg.Port,
		Username:    cfg.Username,
		HasPassword: cfg.Password != "",
	})
}

func (h *ChainProxyHandler) Update(c *gin.Context) {
	var req chainProxyUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid request: "+err.Error())
		return
	}
	in := service.ChainProxyConfig{
		Enabled:  req.Enabled,
		Protocol: req.Protocol,
		Host:     req.Host,
		Port:     req.Port,
		Username: req.Username,
	}
	if req.Password != nil {
		in.Password = *req.Password
	}
	if err := h.settings.UpsertChainProxy(c.Request.Context(), in, req.ClearPassword); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	cfg, _ := h.settings.GetChainProxy(c.Request.Context())
	response.Success(c, chainProxyDTO{
		Enabled: cfg.Enabled, Protocol: cfg.Protocol, Host: cfg.Host, Port: cfg.Port,
		Username: cfg.Username, HasPassword: cfg.Password != "",
	})
}

func (h *ChainProxyHandler) Test(c *gin.Context) {
	var req chainProxyTestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid request: "+err.Error())
		return
	}
	stored, _ := h.settings.GetChainProxy(c.Request.Context())
	cfg := mergeChainProxyForTest(stored, req)
	if cfg.ParsedURL == nil {
		response.JSON(c, http.StatusOK, chainProxyTestResponse{Success: false, Message: "chain proxy config incomplete"})
		return
	}
	start := time.Now()
	transport := &http.Transport{}
	if err := proxyutil.ConfigureTransportProxy(transport, cfg.ParsedURL); err != nil {
		response.JSON(c, http.StatusOK, chainProxyTestResponse{Success: false, Message: err.Error()})
		return
	}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	httpReq, _ := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, "https://api.ipify.org/?format=json", nil)
	resp, err := client.Do(httpReq)
	if err != nil {
		response.JSON(c, http.StatusOK, chainProxyTestResponse{Success: false, Message: err.Error()})
		return
	}
	defer resp.Body.Close()
	ip := readIPifyIP(resp)
	response.JSON(c, http.StatusOK, chainProxyTestResponse{
		Success: resp.StatusCode == http.StatusOK,
		Message: resp.Status,
		LatencyMs: time.Since(start).Milliseconds(),
		IPAddress: ip,
	})
}

// 辅助：把 test 请求覆盖到当前已存配置上。
func mergeChainProxyForTest(stored *service.ChainProxyConfig, req chainProxyTestRequest) service.ChainProxyConfig {
	out := service.ChainProxyConfig{}
	if stored != nil {
		out = *stored
	}
	if req.Enabled != nil { out.Enabled = *req.Enabled }
	if req.Protocol != "" { out.Protocol = req.Protocol }
	if req.Host != "" { out.Host = req.Host }
	if req.Port > 0 { out.Port = req.Port }
	if req.Username != "" { out.Username = req.Username }
	if req.Password != nil { out.Password = *req.Password }
	out.Recompute()
	return out
}
```

`ChainProxyConfig.Recompute()` 加到 `chain_proxy_setting.go`：

```go
func (c *ChainProxyConfig) Recompute() {
	c.ParsedURL = nil
	c.FpHash = ""
	if !c.Enabled || c.Protocol == "" || c.Host == "" || c.Port <= 0 {
		return
	}
	u := &url.URL{
		Scheme: c.Protocol,
		Host:   net.JoinHostPort(c.Host, strconv.Itoa(c.Port)),
	}
	if c.Username != "" {
		u.User = url.UserPassword(c.Username, c.Password)
	}
	c.ParsedURL = u
	sum := sha1.Sum([]byte(u.String()))
	c.FpHash = hex.EncodeToString(sum[:])
}

// readIPifyIP 提取 ipify 返回 JSON 的 ip 字段，失败返回空字符串。
func readIPifyIP(resp *http.Response) string {
	var body struct{ IP string `json:"ip"` }
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil { return "" }
	return body.IP
}
```

handler 文件 imports 加 `encoding/json` 与 `infraerrors`。

- [ ] **Step 5: 注册路由**

`backend/internal/server/routes/admin.go` 在已有 `/admin/proxies` 子组里追加：

```go
admin.GET("/admin/proxies/chain", h.ChainProxy.Get)
admin.PUT("/admin/proxies/chain", h.ChainProxy.Update)
admin.POST("/admin/proxies/chain/test", h.ChainProxy.Test)
```

`Handlers` struct 上加 `ChainProxy *admin.ChainProxyHandler`。

- [ ] **Step 6: wire 注入 + 重生成**

`backend/cmd/server/wire.go` 在 handler.ProviderSet 里加：

```go
admin.NewChainProxyHandler,
```

确认 SettingService 已暴露作为 `admin.ChainProxySettingPort`（接口在 handler 包内定义）。

```bash
cd backend
go generate ./cmd/server
```

- [ ] **Step 7: 跑测试通过**

```bash
cd backend
go test -tags=unit -run TestChainProxyHandler ./internal/handler/admin/...
go build ./...
go test -tags=unit ./...
```

- [ ] **Step 8: commit**

```bash
git add backend/internal/handler/admin/chain_proxy_handler.go \
        backend/internal/handler/admin/chain_proxy_handler_test.go \
        backend/internal/service/chain_proxy_setting.go \
        backend/internal/server/routes/admin.go \
        backend/cmd/server/wire.go backend/cmd/server/wire_gen.go
git commit -m "feat(admin): 翻墙代理配置端点 GET/PUT/test

PUT 在 enabled=true 但缺字段时返回 422 不写入；password 三态
（不修改 / 显式清空 / 覆盖）。Test 端点用提交（或已存）配置经一次
ipify 拿到落地 IP 与延迟。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 11: 出口代理 Test / CheckQuality 通过 chain，并回传 `chained` 字段

**Files:**
- Modify: `backend/internal/service/admin_service.go`
- Modify: `backend/internal/handler/admin/proxy_handler.go`
- Modify: `backend/internal/handler/dto/types.go`
- Modify: `backend/internal/handler/admin/proxy_handler_test.go`

- [ ] **Step 1: 写失败测试**

在 `backend/internal/handler/admin/proxy_handler_test.go` 末尾追加：

```go
func TestProxyHandler_Test_ReportsChainedWhenEligible(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &adminServiceStubChainAware{globalChainEnabled: true}
	stub.testProxyResult = &service.ProxyTestResult{
		Success: true, IPAddress: "1.2.3.4", LatencyMs: 12, Chained: true,
	}
	h := NewProxyHandler(stub)
	r := gin.New()
	r.POST("/admin/proxies/:id/test", h.Test)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/admin/proxies/1/test", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"chained":true`)
}
```

并在 `adminServiceStubChainAware` 上加：

```go
testProxyResult *service.ProxyTestResult
func (s *adminServiceStubChainAware) TestProxy(_ context.Context, _ int64) (*service.ProxyTestResult, error) {
	return s.testProxyResult, nil
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
cd backend
go test -tags=unit -run TestProxyHandler_Test_ReportsChained ./internal/handler/admin/...
```

预期：`service.ProxyTestResult.Chained` 不存在；handler 响应里没有 `chained`。

- [ ] **Step 3: ProxyTestResult 加 Chained**

在 `service.ProxyTestResult`（admin_service.go 内或独立 file）加：

```go
type ProxyTestResult struct {
	// ... 原字段
	Chained bool `json:"chained"`
}
```

- [ ] **Step 4: TestProxy / CheckProxyQuality 走 chain dialer**

`adminService.TestProxy` 内部构造 transport 处：

```go
viaChain := proxy != nil && proxy.ViaChain
chainCfg, _ := s.settingService.GetChainProxy(ctx)
var chainURL *url.URL
if viaChain && chainCfg != nil && chainCfg.Enabled {
	chainURL = chainCfg.ParsedURL
}
transport := &http.Transport{}
if err := proxyutil.ConfigureTransportProxyChain(transport, chainURL, parsedExitURL); err != nil {
	return nil, err
}
client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
// ... 现有 ipify 请求
result.Chained = chainURL != nil
```

`CheckProxyQuality` 同理。

- [ ] **Step 5: handler 透传 + DTO 加 chained**

handler 的 Test / CheckQuality 已经返回 `result`；只要 `result` 有 `chained` 字段、JSON tag 是 `json:"chained"` 即可（gin 的 `response.Success` 走 JSON 序列化）。

`dto.ProxyTestResultDTO` 如果存在，同步加 `Chained bool` 字段。

- [ ] **Step 6: 跑测试通过 + 回归**

```bash
cd backend
go test -tags=unit ./...
```

- [ ] **Step 7: commit**

```bash
git add backend/internal/service/admin_service.go \
        backend/internal/handler/admin/proxy_handler.go \
        backend/internal/handler/admin/proxy_handler_test.go \
        backend/internal/handler/dto/types.go
git commit -m "feat(proxy): TestProxy / CheckQuality 经翻墙跳板并回传 chained 字段

当 proxy.ViaChain=true 且全局翻墙启用时，测试请求也经链路；响应 chained
字段告诉前端这次落地 IP 是经过翻墙后的真实生产路径。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 12: 前端 API 客户端 + Pinia store

**Files:**
- Create: `frontend/src/api/admin/chainProxy.ts`
- Create: `frontend/src/api/admin/__tests__/chainProxy.api.spec.ts`
- Create: `frontend/src/stores/chainProxy.ts`
- Create: `frontend/src/stores/__tests__/chainProxy.store.spec.ts`
- Modify: `frontend/src/types/index.ts` — `Proxy.via_chain`

- [ ] **Step 1: 类型先行**

在 `frontend/src/types/index.ts` 找到 `interface Proxy` 末尾（line ~700）追加：

```ts
  via_chain: boolean
```

- [ ] **Step 2: 写 API 客户端单测（失败）**

`frontend/src/api/admin/__tests__/chainProxy.api.spec.ts`：

```ts
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { apiClient } from '@/api/client'
import { chainProxyAPI } from '@/api/admin/chainProxy'

vi.mock('@/api/client', () => ({
  apiClient: { get: vi.fn(), put: vi.fn(), post: vi.fn() },
}))

describe('chainProxyAPI', () => {
  beforeEach(() => { vi.clearAllMocks() })

  it('get 调用 GET /admin/proxies/chain', async () => {
    (apiClient.get as any).mockResolvedValue({ data: { enabled: false, protocol: '', host: '', port: 0, username: '', has_password: false } })
    const cfg = await chainProxyAPI.get()
    expect(apiClient.get).toHaveBeenCalledWith('/admin/proxies/chain')
    expect(cfg.enabled).toBe(false)
  })

  it('update 调用 PUT 并透传 password 三态', async () => {
    (apiClient.put as any).mockResolvedValue({ data: { enabled: true, protocol: 'socks5', host: '127.0.0.1', port: 7890, username: 'u', has_password: true } })
    await chainProxyAPI.update({ enabled: true, protocol: 'socks5', host: '127.0.0.1', port: 7890, password: null, clear_password: true })
    expect(apiClient.put).toHaveBeenCalledWith('/admin/proxies/chain', expect.objectContaining({ clear_password: true, password: null }))
  })

  it('test 调用 POST /admin/proxies/chain/test', async () => {
    (apiClient.post as any).mockResolvedValue({ data: { success: true, message: 'OK', latency_ms: 12, ip_address: '1.2.3.4' } })
    const r = await chainProxyAPI.test({ enabled: true, protocol: 'socks5', host: '127.0.0.1', port: 7890 })
    expect(apiClient.post).toHaveBeenCalledWith('/admin/proxies/chain/test', expect.any(Object))
    expect(r.success).toBe(true)
  })
})
```

- [ ] **Step 3: 跑测试确认失败**

```bash
cd frontend
pnpm exec vitest run src/api/admin/__tests__/chainProxy.api.spec.ts
```

预期：找不到 `@/api/admin/chainProxy`。

- [ ] **Step 4: 实现 API 客户端**

`frontend/src/api/admin/chainProxy.ts`：

```ts
import { apiClient } from '../client'

export type ChainProxyProtocol = '' | 'http' | 'https' | 'socks5' | 'socks5h'

export interface ChainProxyConfig {
  enabled: boolean
  protocol: ChainProxyProtocol
  host: string
  port: number
  username: string
  has_password: boolean
}

export interface ChainProxyUpdatePayload {
  enabled: boolean
  protocol?: ChainProxyProtocol
  host?: string
  port?: number
  username?: string
  password?: string | null
  clear_password?: boolean
}

export interface ChainProxyTestResult {
  success: boolean
  message: string
  latency_ms: number
  ip_address?: string
}

export const chainProxyAPI = {
  async get(): Promise<ChainProxyConfig> {
    const { data } = await apiClient.get<ChainProxyConfig>('/admin/proxies/chain')
    return data
  },
  async update(payload: ChainProxyUpdatePayload): Promise<ChainProxyConfig> {
    const { data } = await apiClient.put<ChainProxyConfig>('/admin/proxies/chain', payload)
    return data
  },
  async test(payload: Partial<ChainProxyUpdatePayload>): Promise<ChainProxyTestResult> {
    const { data } = await apiClient.post<ChainProxyTestResult>('/admin/proxies/chain/test', payload)
    return data
  },
}

export default chainProxyAPI
```

- [ ] **Step 5: 写 store 单测（失败）**

`frontend/src/stores/__tests__/chainProxy.store.spec.ts`：

```ts
import { setActivePinia, createPinia } from 'pinia'
import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('@/api/admin/chainProxy', () => ({
  chainProxyAPI: {
    get: vi.fn(),
    update: vi.fn(),
    test: vi.fn(),
  },
}))

import { chainProxyAPI } from '@/api/admin/chainProxy'
import { useChainProxyStore } from '@/stores/chainProxy'

describe('chainProxy store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('refresh 拉取并保存配置', async () => {
    (chainProxyAPI.get as any).mockResolvedValue({
      enabled: true, protocol: 'socks5', host: '127.0.0.1', port: 7890, username: 'u', has_password: true,
    })
    const store = useChainProxyStore()
    await store.refresh()
    expect(store.config.enabled).toBe(true)
    expect(store.config.host).toBe('127.0.0.1')
    expect(store.loaded).toBe(true)
  })

  it('init 只拉一次（多次调用幂等）', async () => {
    (chainProxyAPI.get as any).mockResolvedValue({
      enabled: false, protocol: '', host: '', port: 0, username: '', has_password: false,
    })
    const store = useChainProxyStore()
    await store.init()
    await store.init()
    expect(chainProxyAPI.get).toHaveBeenCalledTimes(1)
  })
})
```

- [ ] **Step 6: 跑测试确认失败**

```bash
cd frontend
pnpm exec vitest run src/stores/__tests__/chainProxy.store.spec.ts
```

预期：找不到 store。

- [ ] **Step 7: 实现 store**

`frontend/src/stores/chainProxy.ts`：

```ts
import { defineStore } from 'pinia'
import { chainProxyAPI, type ChainProxyConfig, type ChainProxyUpdatePayload } from '@/api/admin/chainProxy'

const EMPTY: ChainProxyConfig = {
  enabled: false, protocol: '', host: '', port: 0, username: '', has_password: false,
}

interface State {
  config: ChainProxyConfig
  loaded: boolean
  loading: boolean
  error: string | null
}

export const useChainProxyStore = defineStore('chainProxy', {
  state: (): State => ({
    config: { ...EMPTY },
    loaded: false,
    loading: false,
    error: null,
  }),
  actions: {
    async init(): Promise<void> {
      if (this.loaded || this.loading) return
      await this.refresh()
    },
    async refresh(): Promise<void> {
      this.loading = true
      this.error = null
      try {
        this.config = await chainProxyAPI.get()
        this.loaded = true
      } catch (err) {
        this.error = err instanceof Error ? err.message : String(err)
      } finally {
        this.loading = false
      }
    },
    async save(payload: ChainProxyUpdatePayload): Promise<void> {
      this.config = await chainProxyAPI.update(payload)
    },
  },
})
```

- [ ] **Step 8: 全部前端测试通过**

```bash
cd frontend
pnpm exec vitest run src/api/admin/__tests__/chainProxy.api.spec.ts src/stores/__tests__/chainProxy.store.spec.ts
pnpm run typecheck
```

- [ ] **Step 9: commit**

```bash
git add frontend/src/api/admin/chainProxy.ts \
        frontend/src/api/admin/__tests__/chainProxy.api.spec.ts \
        frontend/src/stores/chainProxy.ts \
        frontend/src/stores/__tests__/chainProxy.store.spec.ts \
        frontend/src/types/index.ts
git commit -m "feat(frontend): 翻墙代理 API 客户端 + Pinia store

chainProxyAPI 暴露 get/update/test；useChainProxyStore 缓存全局状态供
后续 ChainProxyPanel 与 ChainProxyToggle 复用。Proxy 类型加 via_chain。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 13: `ChainProxyPanel.vue`（页面顶部全局面板）+ i18n

**Files:**
- Create: `frontend/src/components/admin/proxies/ChainProxyPanel.vue`
- Create: `frontend/src/components/admin/proxies/__tests__/ChainProxyPanel.spec.ts`
- Modify: `frontend/src/views/admin/ProxiesView.vue`
- Modify: `frontend/src/i18n/locales/zh.ts`
- Modify: `frontend/src/i18n/locales/en.ts`

- [ ] **Step 1: 加 i18n key**

`frontend/src/i18n/locales/zh.ts` 找到 `admin.proxies.*` 命名空间，追加：

```ts
chainProxy: {
  title: '翻墙代理（全局）',
  enabled: '已启用',
  disabled: '未启用',
  enableLabel: '启用翻墙代理',
  protocol: '协议',
  host: '主机',
  port: '端口',
  username: '用户名',
  password: '密码',
  hint: '仅作用于已配出口代理且勾选了"经翻墙跳板"的账号',
  save: '保存',
  saving: '保存中…',
  test: '测连通',
  testing: '测试中…',
  testSuccess: '连通成功 · 落地 IP {ip} · {ms}ms',
  testFailed: '连通失败：{msg}',
  clearPassword: '清空密码',
  collapsed: '已折叠',
  passwordPlaceholder: '留空保持不变',
},
```

`en.ts` 同位置加英文对应（直接翻译）。

- [ ] **Step 2: 写组件单测（失败）**

`frontend/src/components/admin/proxies/__tests__/ChainProxyPanel.spec.ts`：

```ts
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('@/api/admin/chainProxy', () => ({
  chainProxyAPI: {
    get: vi.fn().mockResolvedValue({
      enabled: false, protocol: '', host: '', port: 0, username: '', has_password: false,
    }),
    update: vi.fn().mockResolvedValue({ enabled: true, protocol: 'socks5', host: 'h', port: 1, username: '', has_password: false }),
    test: vi.fn().mockResolvedValue({ success: true, message: 'OK', latency_ms: 10, ip_address: '1.2.3.4' }),
  },
}))

import { chainProxyAPI } from '@/api/admin/chainProxy'
import ChainProxyPanel from '@/components/admin/proxies/ChainProxyPanel.vue'

describe('ChainProxyPanel', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('挂载时拉取配置', async () => {
    const w = mount(ChainProxyPanel, { global: { stubs: { Icon: true, Select: true } } })
    await new Promise(r => setTimeout(r, 0))
    expect(chainProxyAPI.get).toHaveBeenCalled()
    expect(w.text()).toContain('翻墙代理')
  })

  it('保存按钮触发 update', async () => {
    const w = mount(ChainProxyPanel, { global: { stubs: { Icon: true, Select: true } } })
    await new Promise(r => setTimeout(r, 0))
    await w.find('input[type=text].chain-host').setValue('127.0.0.1')
    await w.find('input[type=number].chain-port').setValue(7890)
    await w.find('input.chain-enabled').setValue(true)
    await w.find('button.chain-save').trigger('click')
    await new Promise(r => setTimeout(r, 0))
    expect(chainProxyAPI.update).toHaveBeenCalled()
  })

  it('测连通成功后显示 IP', async () => {
    const w = mount(ChainProxyPanel, { global: { stubs: { Icon: true, Select: true } } })
    await new Promise(r => setTimeout(r, 0))
    await w.find('input.chain-host').setValue('127.0.0.1')
    await w.find('input.chain-port').setValue(7890)
    await w.find('button.chain-test').trigger('click')
    await new Promise(r => setTimeout(r, 0))
    expect(w.text()).toContain('1.2.3.4')
  })
})
```

- [ ] **Step 3: 跑测试确认失败**

```bash
cd frontend
pnpm exec vitest run src/components/admin/proxies/__tests__/ChainProxyPanel.spec.ts
```

预期：找不到组件。

- [ ] **Step 4: 实现组件**

`frontend/src/components/admin/proxies/ChainProxyPanel.vue`：

```vue
<template>
  <div class="rounded-lg border border-gray-200 bg-white p-4 shadow-sm dark:border-dark-600 dark:bg-dark-700">
    <div class="flex items-center justify-between">
      <div class="flex items-center gap-2 text-sm font-medium">
        <span>{{ t('admin.proxies.chainProxy.title') }}</span>
        <span
          v-if="store.config.enabled"
          class="badge badge-primary"
        >{{ t('admin.proxies.chainProxy.enabled') }}</span>
        <span v-else class="badge badge-gray">{{ t('admin.proxies.chainProxy.disabled') }}</span>
      </div>
      <button class="text-sm text-gray-500 hover:text-gray-800" @click="collapsed = !collapsed">
        {{ collapsed ? '展开' : '收起' }}
      </button>
    </div>

    <div v-if="!collapsed" class="mt-3 space-y-3">
      <label class="flex items-center gap-2 text-sm">
        <input v-model="form.enabled" type="checkbox" class="chain-enabled" />
        <span>{{ t('admin.proxies.chainProxy.enableLabel') }}</span>
      </label>

      <div class="grid grid-cols-1 gap-3 md:grid-cols-4">
        <div>
          <label class="input-label">{{ t('admin.proxies.chainProxy.protocol') }}</label>
          <select v-model="form.protocol" class="input">
            <option value="">--</option>
            <option value="http">http</option>
            <option value="https">https</option>
            <option value="socks5">socks5</option>
            <option value="socks5h">socks5h</option>
          </select>
        </div>
        <div class="md:col-span-2">
          <label class="input-label">{{ t('admin.proxies.chainProxy.host') }}</label>
          <input v-model="form.host" type="text" class="input chain-host" />
        </div>
        <div>
          <label class="input-label">{{ t('admin.proxies.chainProxy.port') }}</label>
          <input v-model.number="form.port" type="number" min="1" max="65535" class="input chain-port" />
        </div>
      </div>

      <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
        <div>
          <label class="input-label">{{ t('admin.proxies.chainProxy.username') }}</label>
          <input v-model="form.username" type="text" class="input" />
        </div>
        <div>
          <label class="input-label">{{ t('admin.proxies.chainProxy.password') }}</label>
          <input
            v-model="passwordInput"
            :type="showPwd ? 'text' : 'password'"
            class="input"
            :placeholder="store.config.has_password ? t('admin.proxies.chainProxy.passwordPlaceholder') : ''"
          />
        </div>
      </div>

      <p class="text-xs text-gray-500">{{ t('admin.proxies.chainProxy.hint') }}</p>

      <div v-if="testResult" class="text-xs">
        <span v-if="testResult.success" class="text-green-600">
          {{ t('admin.proxies.chainProxy.testSuccess', { ip: testResult.ip_address || '?', ms: testResult.latency_ms }) }}
        </span>
        <span v-else class="text-red-600">
          {{ t('admin.proxies.chainProxy.testFailed', { msg: testResult.message }) }}
        </span>
      </div>

      <div class="flex justify-end gap-2">
        <button class="btn btn-secondary chain-test" :disabled="testing" @click="onTest">
          {{ testing ? t('admin.proxies.chainProxy.testing') : t('admin.proxies.chainProxy.test') }}
        </button>
        <button class="btn btn-primary chain-save" :disabled="saving" @click="onSave">
          {{ saving ? t('admin.proxies.chainProxy.saving') : t('admin.proxies.chainProxy.save') }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { reactive, ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useChainProxyStore } from '@/stores/chainProxy'
import { chainProxyAPI } from '@/api/admin/chainProxy'

const { t } = useI18n()
const store = useChainProxyStore()
const collapsed = ref(localStorage.getItem('admin.proxies.chain.collapsed') === '1')
const showPwd = ref(false)
const saving = ref(false)
const testing = ref(false)
const passwordInput = ref('')
const testResult = ref<null | { success: boolean; message: string; latency_ms: number; ip_address?: string }>(null)

const form = reactive({
  enabled: false,
  protocol: '' as '' | 'http' | 'https' | 'socks5' | 'socks5h',
  host: '',
  port: 0,
  username: '',
})

watchEffect()

function watchEffect() {
  // 初始化与 store 同步
  onMounted(async () => {
    await store.init()
    form.enabled = store.config.enabled
    form.protocol = store.config.protocol
    form.host = store.config.host
    form.port = store.config.port
    form.username = store.config.username
  })
}

async function onSave() {
  saving.value = true
  try {
    await store.save({
      enabled: form.enabled,
      protocol: form.protocol || undefined,
      host: form.host,
      port: form.port,
      username: form.username,
      password: passwordInput.value === '' ? null : passwordInput.value,
      clear_password: false,
    })
    passwordInput.value = ''
  } finally {
    saving.value = false
    localStorage.setItem('admin.proxies.chain.collapsed', collapsed.value ? '1' : '0')
  }
}

async function onTest() {
  testing.value = true
  try {
    testResult.value = await chainProxyAPI.test({
      enabled: form.enabled,
      protocol: form.protocol || undefined,
      host: form.host,
      port: form.port,
      username: form.username,
      password: passwordInput.value === '' ? null : passwordInput.value,
    })
  } finally {
    testing.value = false
  }
}
</script>
```

- [ ] **Step 5: 在 ProxiesView 顶部挂载**

`frontend/src/views/admin/ProxiesView.vue` 找到 `<TablePageLayout>` 内 `<template #filters>` 之上插入：

```vue
<ChainProxyPanel class="mb-3" />
```

并在 `<script setup>` import：

```ts
import ChainProxyPanel from '@/components/admin/proxies/ChainProxyPanel.vue'
```

- [ ] **Step 6: 跑测试通过 + 类型检查**

```bash
cd frontend
pnpm exec vitest run src/components/admin/proxies/__tests__/ChainProxyPanel.spec.ts
pnpm run typecheck
```

- [ ] **Step 7: commit**

```bash
git add frontend/src/components/admin/proxies/ChainProxyPanel.vue \
        frontend/src/components/admin/proxies/__tests__/ChainProxyPanel.spec.ts \
        frontend/src/views/admin/ProxiesView.vue \
        frontend/src/i18n/locales/zh.ts frontend/src/i18n/locales/en.ts
git commit -m "feat(frontend): /admin/proxies 顶部翻墙代理面板

ChainProxyPanel 暴露开关 + 协议/主机/端口/账号/密码 + 保存/测连通；密码
留空表示不修改；测连通调用后端 ipify 报告落地 IP 与延迟。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 14: `ChainProxyToggle.vue` + 三个表单集成 + 行徽章 + 全局横幅

**Files:**
- Create: `frontend/src/components/admin/proxies/ChainProxyToggle.vue`
- Create: `frontend/src/components/admin/proxies/__tests__/ChainProxyToggle.spec.ts`
- Modify: `frontend/src/views/admin/ProxiesView.vue`
- Modify: `frontend/src/i18n/locales/zh.ts` 与 `en.ts`

- [ ] **Step 1: i18n key**

`zh.ts` 在 `chainProxy` 子节点下追加：

```ts
viaToggleLabel: '经翻墙代理跳板',
viaToggleHelp: '开启后，本代理出口请求会先经全局翻墙代理跳板',
viaToggleGlobalEnabled: '当前全局翻墙代理：已启用 {scheme}://{host}:{port}',
viaToggleGlobalDisabled: '当前全局翻墙代理未启用，此选项暂不生效',
rowBadgeActive: '跳板中',
rowBadgePending: '跳板（待全局开启）',
banner: '翻墙代理已启用 · {scheme}://{host}:{port} · 当前 {n} 条出口代理参与跳板',
```

`en.ts` 同位置加。

- [ ] **Step 2: 写组件单测（失败）**

`frontend/src/components/admin/proxies/__tests__/ChainProxyToggle.spec.ts`：

```ts
import { mount } from '@vue/test-utils'
import { describe, it, expect } from 'vitest'
import ChainProxyToggle from '@/components/admin/proxies/ChainProxyToggle.vue'

describe('ChainProxyToggle', () => {
  it('显示全局已启用提示', () => {
    const w = mount(ChainProxyToggle, {
      props: { modelValue: true, globalEnabled: true, globalScheme: 'socks5', globalHost: '127.0.0.1', globalPort: 7890 },
    })
    expect(w.text()).toContain('已启用')
    expect(w.text()).toContain('socks5')
  })

  it('显示全局未启用提示', () => {
    const w = mount(ChainProxyToggle, {
      props: { modelValue: false, globalEnabled: false },
    })
    expect(w.text()).toContain('未启用')
  })

  it('emits update:modelValue', async () => {
    const w = mount(ChainProxyToggle, {
      props: { modelValue: false, globalEnabled: true, globalScheme: 'socks5', globalHost: 'h', globalPort: 1 },
    })
    await w.find('input[type=checkbox]').setValue(true)
    expect(w.emitted('update:modelValue')?.[0]).toEqual([true])
  })
})
```

- [ ] **Step 3: 跑测试确认失败**

```bash
cd frontend
pnpm exec vitest run src/components/admin/proxies/__tests__/ChainProxyToggle.spec.ts
```

- [ ] **Step 4: 实现组件**

`frontend/src/components/admin/proxies/ChainProxyToggle.vue`：

```vue
<template>
  <div class="rounded-md border border-gray-200 p-3 dark:border-dark-600">
    <label class="flex items-start gap-2 text-sm">
      <input
        type="checkbox"
        :checked="modelValue"
        class="mt-0.5"
        @change="onChange"
      />
      <span>
        <span class="font-medium">{{ t('admin.proxies.chainProxy.viaToggleLabel') }}</span>
        <span class="ml-1 text-xs text-gray-500">{{ t('admin.proxies.chainProxy.viaToggleHelp') }}</span>
      </span>
    </label>
    <p class="mt-2 text-xs text-gray-500">
      <span v-if="globalEnabled">
        {{ t('admin.proxies.chainProxy.viaToggleGlobalEnabled', { scheme: globalScheme, host: globalHost, port: globalPort }) }}
      </span>
      <span v-else class="text-amber-600 dark:text-amber-400">
        {{ t('admin.proxies.chainProxy.viaToggleGlobalDisabled') }}
      </span>
    </p>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
const { t } = useI18n()

const props = defineProps<{
  modelValue: boolean
  globalEnabled: boolean
  globalScheme?: string
  globalHost?: string
  globalPort?: number
}>()
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>()

function onChange(ev: Event) {
  emit('update:modelValue', (ev.target as HTMLInputElement).checked)
}
</script>
```

- [ ] **Step 5: 接入 ProxiesView 三个表单**

打开 `frontend/src/views/admin/ProxiesView.vue`：

**A. 添加 ref + 默认计算**：

```ts
const chainStore = useChainProxyStore()
const createForm = reactive({ /* 原字段 */, via_chain: false })
const editForm = reactive({ /* 原字段 */, via_chain: false })
const batchViaChain = ref(false)

watch(() => chainStore.config.enabled, (en) => {
  // 打开"添加代理"弹框时实时同步默认
  if (showCreateModal.value) {
    createForm.via_chain = en
    batchViaChain.value = en
  }
})
```

`onMounted` 已有调 `loadProxies`；同时调 `chainStore.init()`。

打开 createModal 的入口（`@click="showCreateModal = true"`）改为方法 `openCreateModal()`：

```ts
function openCreateModal() {
  createForm.via_chain = chainStore.config.enabled
  batchViaChain.value = chainStore.config.enabled
  showCreateModal.value = true
}
```

打开 editModal 的入口同理：

```ts
function openEditModal(p: Proxy) {
  Object.assign(editForm, { /* 原字段拷贝 */, via_chain: p.via_chain })
  editingProxy.value = p
  showEditModal.value = true
}
```

**B. 在三个表单中插入 toggle**：

标准添加表单底部：

```vue
<ChainProxyToggle
  v-model="createForm.via_chain"
  :global-enabled="chainStore.config.enabled"
  :global-scheme="chainStore.config.protocol"
  :global-host="chainStore.config.host"
  :global-port="chainStore.config.port"
/>
```

快捷添加（batch）`<textarea>` 下方：

```vue
<ChainProxyToggle
  v-model="batchViaChain"
  :global-enabled="chainStore.config.enabled"
  :global-scheme="chainStore.config.protocol"
  :global-host="chainStore.config.host"
  :global-port="chainStore.config.port"
/>
```

编辑表单底部同样塞一个，`v-model="editForm.via_chain"`。

**C. 提交时 payload 带 via_chain**：

`handleCreateProxy` 把 `via_chain: createForm.via_chain` 加进 createProxy 调用。

`handleBatchCreate` 把 `batchViaChain.value` 透传给每个 item：

```ts
const items = parsedItems.map(item => ({ ...item, via_chain: batchViaChain.value }))
await proxiesAPI.batchCreate(items)
```

`proxiesAPI.batchCreate` 的入参类型在 `frontend/src/api/admin/proxies.ts` 加 `via_chain?: boolean`。

`handleUpdateProxy` 把 `via_chain: editForm.via_chain` 加进 update 调用，update API 入参类型同步加 `via_chain?: boolean`。

**D. 行徽章**：

DataTable 协议列旁新增一个 `cell` 模板：

```vue
<template #cell-via_chain="{ row }">
  <span
    v-if="row.via_chain && chainStore.config.enabled"
    class="badge badge-primary"
  >{{ t('admin.proxies.chainProxy.rowBadgeActive') }}</span>
  <span
    v-else-if="row.via_chain"
    class="badge badge-gray"
  >{{ t('admin.proxies.chainProxy.rowBadgePending') }}</span>
</template>
```

`columns` 数组添加：

```ts
{ key: 'via_chain', label: '跳板', sortable: false, width: 120 },
```

**E. 全局横幅**：

`<template #table>` 内 DataTable 之上：

```vue
<div
  v-if="chainStore.config.enabled && proxiesViaChainCount > 0"
  class="mb-3 rounded-md border border-blue-200 bg-blue-50 px-3 py-2 text-xs text-blue-800 dark:border-blue-800 dark:bg-blue-900/20 dark:text-blue-200"
>
  {{ t('admin.proxies.chainProxy.banner', {
    scheme: chainStore.config.protocol,
    host: chainStore.config.host,
    port: chainStore.config.port,
    n: proxiesViaChainCount
  }) }}
</div>
```

```ts
const proxiesViaChainCount = computed(() => proxies.value.filter(p => p.via_chain).length)
```

- [ ] **Step 6: 跑测试 + 类型检查 + 构建**

```bash
cd frontend
pnpm exec vitest run src/components/admin/proxies/__tests__/ChainProxyToggle.spec.ts
pnpm run typecheck
pnpm run lint:check
```

- [ ] **Step 7: 浏览器自测（critical path）**

```bash
cd backend && go run ./cmd/server &
cd frontend && pnpm run dev
```

打开 http://localhost:3000/admin/proxies：
1. 顶部面板填本机已知翻墙代理（如 socks5 127.0.0.1:7890）→ 启用 → 保存
2. 测连通 → 应看到落地 IP 与延迟
3. 点"添加代理" → 标准添加 → "经翻墙代理跳板" 默认勾选 → 提交
4. 切到"快捷添加" tab → 同样默认勾选；粘贴一行代理 → 提交
5. 列表行出现"跳板中"蓝色徽章；横幅显示"参与跳板 N 条"
6. 关闭顶部面板开关 → 保存 → 行徽章变为"待全局开启" → 横幅消失

- [ ] **Step 8: commit**

```bash
git add frontend/src/components/admin/proxies/ChainProxyToggle.vue \
        frontend/src/components/admin/proxies/__tests__/ChainProxyToggle.spec.ts \
        frontend/src/views/admin/ProxiesView.vue \
        frontend/src/api/admin/proxies.ts \
        frontend/src/i18n/locales/zh.ts frontend/src/i18n/locales/en.ts
git commit -m "feat(frontend): 出口代理三表单接入 via_chain + 行徽章 + 全局横幅

ChainProxyToggle 复用于标准添加 / 快捷添加 / 编辑三个表单；初始值按
chainStore.config.enabled 推断；批量整批共享一个值。表格行展示跳板状态
徽章；表头横幅显示参与跳板的代理总数。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## Task 15: 端到端集成测试（chain 真实生效）

**Files:**
- Create: `backend/internal/integration/chain_proxy_e2e_test.go`

- [ ] **Step 1: 写 e2e 测试（失败）**

`backend/internal/integration/chain_proxy_e2e_test.go`：

```go
//go:build e2e

package integration

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestChainProxy_E2E_TwoHops(t *testing.T) {
	// 上游 echo
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(w, r.Body)
	}))
	defer upstream.Close()

	// 起一个本地 SOCKS5 作为 exit；记录目标
	exitAddr, exitTargets, closeExit := proxyutil.StartMockSOCKS5ForE2E(t)
	defer closeExit()
	// 起一个本地 SOCKS5 作为 chain；记录目标
	chainAddr, chainTargets, closeChain := proxyutil.StartMockSOCKS5ForE2E(t)
	defer closeChain()

	cfg := &config.Config{}
	upstreamSvc := repository.NewHTTPUpstream(cfg).(*repository.HTTPUpstreamService)
	chainURL, _ := url.Parse("socks5://" + chainAddr)
	var enabled atomic.Bool
	enabled.Store(true)
	upstreamSvc.SetChainResolver(func(_ context.Context) *service.ChainProxyConfig {
		if !enabled.Load() { return &service.ChainProxyConfig{} }
		return &service.ChainProxyConfig{Enabled: true, ParsedURL: chainURL, FpHash: "fp"}
	})

	exitProxyURL := "socks5://" + exitAddr
	upURL, _ := url.Parse(upstream.URL)

	// viaChain=true：chain 应见到 exitAddr，exit 应见到 upstream host:port
	req, _ := http.NewRequest(http.MethodPost, upstream.URL, nil)
	resp, err := upstreamSvc.Do(req, exitProxyURL, true, 1, 0)
	require.NoError(t, err)
	resp.Body.Close()

	select {
	case got := <-chainTargets:
		require.Equal(t, exitAddr, got)
	case <-time.After(2 * time.Second):
		t.Fatal("chain 未收到 exit 地址")
	}
	select {
	case got := <-exitTargets:
		require.Equal(t, upURL.Host, got)
	case <-time.After(2 * time.Second):
		t.Fatal("exit 未收到上游目标")
	}

	// viaChain=false：chain 不应被使用
	req2, _ := http.NewRequest(http.MethodPost, upstream.URL, nil)
	_, err = upstreamSvc.Do(req2, exitProxyURL, false, 1, 0)
	require.NoError(t, err)
	select {
	case <-chainTargets:
		t.Fatal("viaChain=false 时不应触达 chain")
	case <-time.After(300 * time.Millisecond):
		// ok
	}
	select {
	case <-exitTargets:
		// 预期 exit 仍被使用
	case <-time.After(2 * time.Second):
		t.Fatal("viaChain=false 时 exit 应被直连")
	}
}
```

注意 `proxyutil.StartMockSOCKS5ForE2E` 需要把 Task 3 的 `startMockSOCKS5` 提到非 test 文件或者复制一份；可以新增一个 `chain_test_export_e2e.go`：

```go
//go:build e2e

package proxyutil

import "testing"

func StartMockSOCKS5ForE2E(t *testing.T) (string, <-chan string, func()) {
	return startMockSOCKS5(t)
}
```

且 `chain_test_helpers.go` 的 build tag 改成 `//go:build unit || e2e`。

- [ ] **Step 2: 跑测试通过**

```bash
cd backend
go test -tags=e2e -v -timeout=300s -run TestChainProxy_E2E ./internal/integration/...
```

预期：PASS。两次 Do 分别经过两跳与一跳。

- [ ] **Step 3: commit**

```bash
git add backend/internal/integration/chain_proxy_e2e_test.go \
        backend/internal/pkg/proxyutil/chain_test_export_e2e.go \
        backend/internal/pkg/proxyutil/chain_test_helpers.go
git commit -m "test(integration): 翻墙代理端到端两跳路径打通验证

起本地 SOCKS5×2 + httptest 上游：viaChain=true 时 chain → exit → upstream，
viaChain=false 时仅 exit → upstream，断言两跳目标。

Co-Authored-By: Claude Opus 4.7 (1M context) <noreply@anthropic.com>"
```

---

## 自查（Self-Review）

**Spec 覆盖核对：**

| Spec 段落 | Plan 中位置 | 备注 |
|---|---|---|
| §1 目标 / Non-goals | Task 1-15 整体 | 链路接入 + per-proxy 开关全部覆盖 |
| §2 需求确认 | Task 1（迁移 default true）+ Task 9（前端默认从全局推断）+ Task 10（端点） | 每代理粒度、新代理默认、老代理默认均落实 |
| §3 数据模型（settings 6 key） | Task 2 | 含 ChainProxyConfig + cache + invalidation |
| §3 数据模型（proxy.via_chain） | Task 1 | ent + migration + service.Proxy.ViaChain |
| §3 决策矩阵 | Task 7（chainKey 解析）+ Task 11（test 行为） | viaChain 与 globalEnabled 二元逻辑落实在 resolveChainURL |
| §4.1 ChainDialer 4×4 | Task 3 | 协议矩阵单测齐全 |
| §4.2 ConfigureTransportProxyChain | Task 4 | helper + 测试 |
| §4.3 TLS 指纹整合 | Task 5 + Task 7 Step 5 | WithParentDialer 选项 + buildUpstreamTransportWithTLSFingerprint 接 chain |
| §4.4 接入点 + 缓存键 | Task 7 | chainKey、shouldReuseEntry、resolveChainURL |
| §4.4 调用方 mechanical pass | Task 8 | 按文件分组 |
| §5.1 路由 | Task 10 Step 5 | 三个端点 |
| §5.2 Handler | Task 10 Step 4 | DTO/请求结构齐全 |
| §5.3 Password 三态 | Task 10 Step 1 测试 + Step 3 实现 | omit / clear_password / 覆盖 |
| §5.4 出口代理 CRUD | Task 9 | Create/Update/Batch + nil 兜底默认 |
| §6.1 ChainProxyPanel | Task 13 | 折叠、密码占位、测连通展示 |
| §6.2 三表单 toggle | Task 14 | 标准/快捷/编辑全覆盖 |
| §6.3 行徽章 | Task 14 Step 5 D | active / pending 两态 |
| §6.4 API 客户端 | Task 12 | get/update/test |
| §6.5 全局横幅 | Task 14 Step 5 E | 启用且有 via_chain 代理时显示 |
| §7 测试集成 chain | Task 11 | TestProxy / CheckProxyQuality |
| §8 错误处理 | Task 7（dial 失败）+ Task 10（422 半成品）+ Task 11（chained 标记） | 主要场景覆盖；ops 错误事件保留现有重试链路 |
| §9 测试 | Task 1/2/3/9/10/11/12/13/14/15 | 后端单测、e2e、前端 vitest |
| §10 反模式 | Task 1（ent + migration）+ Task 6（interface stubs）+ Task 7（wire_gen） | 全部带显式提示 |
| §12 实施顺序 | Task 1-15 | 与 spec §12 顺序一致 |

**Placeholder 扫描：** 全文搜 "TBD" / "TODO（不含我们故意放的 `TODO(chain)`）" / "fill in" / "implement later" — 无遗漏。

**类型一致性：**
- `service.ChainProxyConfig` 在 Task 2 定义，Task 7/10/11/12 引用一致
- `service.Proxy.ViaChain bool` 在 Task 1 定义，Task 7/8/9/11 全部引用一致
- `ChainProxySettingPort` 在 Task 10 定义在 handler 包，避免 handler 直依赖 SettingService
- 前端 `ChainProxyConfig.protocol: ChainProxyProtocol` 与后端 `proxy.chain.protocol` enum 对齐
- `chained` 出现在 Task 11（后端 `ProxyTestResult.Chained`）；前端 Task 14 不强依赖此字段，仅在测试结果区域可选展示，避免循环依赖

**潜在风险点（实施时关注）：**
- Task 6 改全 stubs 时，若漏改某个 stub，会触发 "does not implement HTTPUpstream"。请按 Step 1 grep 列表逐个核对。
- Task 7 改 `httpUpstreamService` 命名为可导出 `HTTPUpstreamService`：会牵动 wire_gen 与可能的内部 type assertion；可以改用「构造函数返回 (`HTTPUpstream`, `func(...)`)」模式避免导出。
- Task 8 mechanical pass 文件多，建议每文件一次小提交，review 友好。
- Task 13 ChainProxyPanel 的 `watchEffect` 是函数名重名陷阱（与 vue 自带 `watchEffect` 同名），建议把那个本地函数改名为 `_initFormFromStore`，避免歧义。

---

## 执行选项

Plan complete and saved to `docs/superpowers/plans/2026-05-15-upstream-proxy-chain.md`. Two execution options:

**1. Subagent-Driven (recommended)** — 每个 Task 派发独立 subagent 实现，task 间 review；快速迭代、上下文干净。

**2. Inline Execution** — 在当前会话用 executing-plans 批量执行，按 checkpoint 暂停 review。

请选择？

