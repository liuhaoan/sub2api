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
