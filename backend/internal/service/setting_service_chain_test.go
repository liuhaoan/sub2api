//go:build unit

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
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.data[k]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: k, Value: v}, nil
}
func (r *memorySettingRepo) GetValue(_ context.Context, k string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.data[k], nil
}
func (r *memorySettingRepo) Set(_ context.Context, k, v string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data[k] = v
	return nil
}
func (r *memorySettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.data[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *memorySettingRepo) SetMultiple(_ context.Context, m map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range m {
		r.data[k] = v
	}
	return nil
}
func (r *memorySettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]string{}
	for k, v := range r.data {
		out[k] = v
	}
	return out, nil
}
func (r *memorySettingRepo) Delete(_ context.Context, k string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.data, k)
	return nil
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

func TestSettingService_ChainProxyCache_UsernameOnlyOmitsTrailingColon(t *testing.T) {
	ctx := context.Background()
	repo := newMemorySettingRepo()
	s := NewSettingService(repo, &config.Config{})

	require.NoError(t, repo.SetMultiple(ctx, map[string]string{
		SettingKeyChainProxyEnabled:  "true",
		SettingKeyChainProxyProtocol: "socks5",
		SettingKeyChainProxyHost:     "127.0.0.1",
		SettingKeyChainProxyPort:     "7890",
		SettingKeyChainProxyUsername: "alice",
		// 无 password
	}))
	s.InvalidateChainProxyCache()

	cfg, err := s.GetChainProxy(ctx)
	require.NoError(t, err)
	require.True(t, cfg.Enabled)
	require.NotNil(t, cfg.ParsedURL)
	require.Equal(t, "socks5://alice@127.0.0.1:7890", cfg.ParsedURL.String(),
		"username-only 时 URL 不能含尾随冒号，否则部分代理服务器认证会失败")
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
