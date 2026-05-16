//go:build e2e

package integration

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// stubChainResolver 实现 repository.ChainProxyResolver 接口。
type stubChainResolver struct {
	current atomic.Pointer[service.ChainProxyConfig]
}

// 编译期确认实现接口。
var _ repository.ChainProxyResolver = (*stubChainResolver)(nil)

func (s *stubChainResolver) GetChainProxy(_ context.Context) (*service.ChainProxyConfig, error) {
	c := s.current.Load()
	if c == nil {
		return &service.ChainProxyConfig{}, nil
	}
	return c, nil
}

func TestChainProxy_E2E_TwoHops(t *testing.T) {
	// 1) 上游 echo HTTP 服务
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write(body)
	}))
	defer upstream.Close()
	upURL, _ := url.Parse(upstream.URL)

	// 2) 起两个本地 SOCKS5：一个作 exit，一个作 chain
	exitAddr, exitTargets, closeExit := proxyutil.StartMockSOCKS5ForE2E(t)
	defer closeExit()
	chainAddr, chainTargets, closeChain := proxyutil.StartMockSOCKS5ForE2E(t)
	defer closeChain()

	chainURL, _ := url.Parse("socks5://" + chainAddr)
	resolver := &stubChainResolver{}
	resolver.current.Store(&service.ChainProxyConfig{Enabled: true, ParsedURL: chainURL, FpHash: "fp-1"})

	cfg := &config.Config{}
	upstreamSvc := repository.NewHTTPUpstreamWithChain(cfg, resolver)

	exitProxyURL := "socks5://" + exitAddr

	// 3) viaChain=true：chain 应见到 exitAddr，exit 应见到 upstream host
	body1 := "hello-chain"
	req, _ := http.NewRequest(http.MethodPost, upstream.URL, strings.NewReader(body1))
	resp, err := upstreamSvc.Do(req, exitProxyURL, true, 1, 0)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.Equal(t, body1, string(got))

	select {
	case gotTarget := <-chainTargets:
		require.Equal(t, exitAddr, gotTarget, "chain 应见到 exit 地址")
	case <-time.After(3 * time.Second):
		t.Fatal("chain 未收到 exit 地址（viaChain=true 路径未生效）")
	}
	select {
	case gotTarget := <-exitTargets:
		require.Equal(t, upURL.Host, gotTarget, "exit 应见到上游目标")
	case <-time.After(3 * time.Second):
		t.Fatal("exit 未收到上游目标")
	}

	// 4) viaChain=false：chain 不应被使用
	body2 := "hello-direct"
	req2, _ := http.NewRequest(http.MethodPost, upstream.URL, strings.NewReader(body2))
	resp2, err := upstreamSvc.Do(req2, exitProxyURL, false, 2, 0)
	require.NoError(t, err)
	got2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	require.Equal(t, body2, string(got2))

	select {
	case <-chainTargets:
		t.Fatal("viaChain=false 时不应触达 chain")
	case <-time.After(500 * time.Millisecond):
		// expected
	}
	select {
	case gotTarget := <-exitTargets:
		require.Equal(t, upURL.Host, gotTarget)
	case <-time.After(3 * time.Second):
		t.Fatal("viaChain=false 时 exit 应被直连")
	}

	// 5) 全局 chain 关闭后即使 viaChain=true 也不走 chain
	resolver.current.Store(&service.ChainProxyConfig{}) // disabled
	body3 := "hello-disabled"
	req3, _ := http.NewRequest(http.MethodPost, upstream.URL, strings.NewReader(body3))
	resp3, err := upstreamSvc.Do(req3, exitProxyURL, true, 3, 0)
	require.NoError(t, err)
	got3, _ := io.ReadAll(resp3.Body)
	resp3.Body.Close()
	require.Equal(t, body3, string(got3))

	select {
	case <-chainTargets:
		t.Fatal("全局 chain 关闭时不应触达 chain")
	case <-time.After(500 * time.Millisecond):
		// expected
	}
	select {
	case gotTarget := <-exitTargets:
		require.Equal(t, upURL.Host, gotTarget)
	case <-time.After(3 * time.Second):
		t.Fatal("全局 chain 关闭时 exit 应被直连")
	}
}
