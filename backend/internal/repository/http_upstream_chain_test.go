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
	u := &httpUpstreamService{cfg: cfg, clients: make(map[string]*upstreamClientEntry)}

	chainURL, _ := url.Parse("socks5://127.0.0.1:1080")
	var enabled atomic.Bool
	enabled.Store(true)
	u.chainResolver = func(_ context.Context) *service.ChainProxyConfig {
		if !enabled.Load() {
			return &service.ChainProxyConfig{}
		}
		return &service.ChainProxyConfig{Enabled: true, ParsedURL: chainURL, FpHash: "fp-1"}
	}

	// viaChain=false 与 viaChain=true 的客户端应进入不同缓存条目
	req1, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, _ = u.Do(req1, "http://exit:8080", false, 1, 0)
	req2, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, _ = u.Do(req2, "http://exit:8080", true, 1, 0)

	require.Equal(t, 2, len(u.clients), "viaChain 真假应在不同缓存条目")
}

func TestHTTPUpstream_ChainConfigChangeEvictsTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := &config.Config{}
	u := &httpUpstreamService{cfg: cfg, clients: make(map[string]*upstreamClientEntry)}

	chainURL1, _ := url.Parse("socks5://127.0.0.1:1080")
	chainURL2, _ := url.Parse("socks5://127.0.0.1:1090")
	var current atomic.Pointer[service.ChainProxyConfig]
	current.Store(&service.ChainProxyConfig{Enabled: true, ParsedURL: chainURL1, FpHash: "fp-1"})
	u.chainResolver = func(_ context.Context) *service.ChainProxyConfig { return current.Load() }

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, _ = u.Do(req, "http://exit:8080", true, 1, 0)
	keysBefore := snapshotKeys(u)

	current.Store(&service.ChainProxyConfig{Enabled: true, ParsedURL: chainURL2, FpHash: "fp-2"})
	req2, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, _ = u.Do(req2, "http://exit:8080", true, 1, 0)
	keysAfter := snapshotKeys(u)

	require.NotEqual(t, keysBefore, keysAfter, "chain 配置切换后缓存键必须变化")
}

func snapshotKeys(u *httpUpstreamService) []string {
	u.mu.RLock()
	defer u.mu.RUnlock()
	out := make([]string, 0, len(u.clients))
	for k := range u.clients {
		out = append(out, k)
	}
	return out
}
