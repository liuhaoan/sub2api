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
		name         string
		parentScheme string
		exitScheme   string
		startParent  func(*testing.T) (string, <-chan string, func())
		startExit    func(*testing.T) (string, <-chan string, func())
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

// TestChainDialer_SOCKS5UserPassAuth 覆盖 SOCKS5 user/pass 子协商：
// parent 与 exit 都要求 user/pass 认证；URL 含 userinfo；mock 服务器校验凭据。
func TestChainDialer_SOCKS5UserPassAuth(t *testing.T) {
	echoHost, echoPort, closeEcho := startEchoServer(t)
	defer closeEcho()
	echoTarget := fmt.Sprintf("%s:%d", echoHost, echoPort)

	parentAddr, parentTargets, closeP := startMockSOCKS5WithAuth(t, "alice", "p1")
	defer closeP()
	exitAddr, exitTargets, closeE := startMockSOCKS5WithAuth(t, "bob", "p2")
	defer closeE()

	parentURL, _ := url.Parse("socks5://alice:p1@" + parentAddr)
	exitURL, _ := url.Parse("socks5://bob:p2@" + exitAddr)

	d, err := ChainDialer(parentURL, exitURL)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", echoTarget)
	require.NoError(t, err)
	defer conn.Close()

	payload := []byte("ping-auth")
	_, err = conn.Write(payload)
	require.NoError(t, err)
	buf := make([]byte, len(payload))
	_, err = conn.Read(buf)
	require.NoError(t, err)
	require.Equal(t, payload, buf)

	select {
	case got := <-parentTargets:
		require.Equal(t, exitAddr, got)
	case <-time.After(2 * time.Second):
		t.Fatal("parent 未收到 dial 目标（user/pass auth 路径）")
	}
	select {
	case got := <-exitTargets:
		require.Equal(t, echoTarget, got)
	case <-time.After(2 * time.Second):
		t.Fatal("exit 未收到最终目标（user/pass auth 路径）")
	}
}

// TestChainDialer_HTTPProxyAuthorization 覆盖 HTTP CONNECT 的 Proxy-Authorization Basic 认证。
// parent 与 exit 都要求 auth header；URL 含 userinfo；mock 服务器校验响应头。
func TestChainDialer_HTTPProxyAuthorization(t *testing.T) {
	echoHost, echoPort, closeEcho := startEchoServer(t)
	defer closeEcho()
	echoTarget := fmt.Sprintf("%s:%d", echoHost, echoPort)

	// "alice:p1" base64 = YWxpY2U6cDE=
	// "bob:p2"   base64 = Ym9iOnAy
	parentAddr, parentTargets, closeP := startMockHTTPConnectWithAuth(t, "Basic YWxpY2U6cDE=")
	defer closeP()
	exitAddr, exitTargets, closeE := startMockHTTPConnectWithAuth(t, "Basic Ym9iOnAy")
	defer closeE()

	parentURL, _ := url.Parse("http://alice:p1@" + parentAddr)
	exitURL, _ := url.Parse("http://bob:p2@" + exitAddr)

	d, err := ChainDialer(parentURL, exitURL)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", echoTarget)
	require.NoError(t, err)
	defer conn.Close()

	payload := []byte("ping-http-auth")
	_, err = conn.Write(payload)
	require.NoError(t, err)
	buf := make([]byte, len(payload))
	_, err = conn.Read(buf)
	require.NoError(t, err)
	require.Equal(t, payload, buf)

	select {
	case got := <-parentTargets:
		require.Equal(t, exitAddr, got)
	case <-time.After(2 * time.Second):
		t.Fatal("parent 未收到 CONNECT 目标（auth 路径）")
	}
	select {
	case got := <-exitTargets:
		require.Equal(t, echoTarget, got)
	case <-time.After(2 * time.Second):
		t.Fatal("exit 未收到 CONNECT 目标（auth 路径）")
	}
}
