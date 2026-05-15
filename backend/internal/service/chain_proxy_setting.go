package service

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

// ChainProxyConfig 翻墙代理链全局配置（从 settings 表读取，60s 进程内缓存）。
type ChainProxyConfig struct {
	Enabled   bool
	Protocol  string
	Host      string
	Port      int
	Username  string
	Password  string
	ParsedURL *url.URL
	// FpHash 是 ParsedURL.String() 的 SHA-1 前缀，用于日志去重与指纹标识。
	FpHash string
}

type cachedChainProxy struct {
	cfg       *ChainProxyConfig
	expiresAt int64 // unix nano
}

const (
	chainProxyCacheTTL  = 60 * time.Second
	chainProxyErrorTTL  = 5 * time.Second
	chainProxyDBTimeout = 5 * time.Second
	chainProxyCacheKey  = "chain_proxy"
)

var (
	chainProxyCache atomic.Value    // *cachedChainProxy
	chainProxySF    singleflight.Group
)

// GetChainProxy 返回当前生效的翻墙代理链配置。
// 配置来自 settings 表，进程内缓存 60s（错误时缓存 5s）。
// 半成品配置（enabled=true 但缺少 host/port）会安全降级为 disabled。
func (s *SettingService) GetChainProxy(ctx context.Context) (*ChainProxyConfig, error) {
	// fast-path: 缓存未过期直接返回
	if v := chainProxyCache.Load(); v != nil {
		if c, ok := v.(*cachedChainProxy); ok && c != nil && time.Now().UnixNano() < c.expiresAt {
			return c.cfg, nil
		}
	}

	// slow-path: singleflight 防止 thundering herd
	result, err, _ := chainProxySF.Do(chainProxyCacheKey, func() (any, error) {
		// double-check：进入 singleflight 后再确认一次缓存（与 backendModeCache / gatewayForwardingCache 一致）
		if v := chainProxyCache.Load(); v != nil {
			if c, ok := v.(*cachedChainProxy); ok && c != nil && time.Now().UnixNano() < c.expiresAt {
				return c.cfg, nil
			}
		}

		// DB 查询用独立超时 ctx，剥离请求 ctx 的取消信号但保留 value chain（trace/logger）
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), chainProxyDBTimeout)
		defer cancel()

		cfg, loadErr := s.loadChainProxyFromDB(dbCtx)
		if loadErr != nil {
			slog.Warn("failed to load chain proxy settings", "error", loadErr)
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

// InvalidateChainProxyCache 清除进程内缓存，使下一次 GetChainProxy 强制从 DB 重新加载。
// 在 refreshCachedSettings 中调用，确保管理员修改 proxy.chain.* 后立即生效。
func (s *SettingService) InvalidateChainProxyCache() {
	chainProxyCache.Store((*cachedChainProxy)(nil))
	chainProxySF.Forget(chainProxyCacheKey)
}

// loadChainProxyFromDB 从数据库读取 6 个 proxy.chain.* key，组装 ChainProxyConfig。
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

	// 只有同时满足 enabled=true && protocol && host && port > 0 才算完整配置
	if values[SettingKeyChainProxyEnabled] == "true" &&
		cfg.Protocol != "" && cfg.Host != "" && cfg.Port > 0 {
		u := &url.URL{
			Scheme: cfg.Protocol,
			Host:   net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		}
		if cfg.Username != "" {
			if cfg.Password != "" {
				u.User = url.UserPassword(cfg.Username, cfg.Password)
			} else {
				u.User = url.User(cfg.Username)
			}
		}
		cfg.Enabled = true
		cfg.ParsedURL = u
		sum := sha1.Sum([]byte(u.String()))
		cfg.FpHash = hex.EncodeToString(sum[:])
	}
	return cfg, nil
}
