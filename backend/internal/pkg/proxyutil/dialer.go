// Package proxyutil 提供统一的代理配置功能
//
// 支持的代理协议：
//   - HTTP/HTTPS: 通过 Transport.Proxy 设置
//   - SOCKS5: 通过 Transport.DialContext 设置（客户端本地解析 DNS）
//   - SOCKS5H: 通过 Transport.DialContext 设置（代理端远程解析 DNS，推荐）
//
// 注意：proxyurl.Parse() 会自动将 socks5:// 升级为 socks5h://，
// 确保 DNS 也由代理端解析，防止 DNS 泄漏。
package proxyutil

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/proxy"
)

// ConfigureTransportProxy 根据代理 URL 配置 Transport
//
// 支持的协议：
//   - http/https: 设置 transport.Proxy
//   - socks5: 设置 transport.DialContext（客户端本地解析 DNS）
//   - socks5h: 设置 transport.DialContext（代理端远程解析 DNS，推荐）
//
// 参数：
//   - transport: 需要配置的 http.Transport
//   - proxyURL: 代理地址，nil 表示直连
//
// 返回：
//   - error: 代理配置错误（协议不支持或 dialer 创建失败）
func ConfigureTransportProxy(transport *http.Transport, proxyURL *url.URL) error {
	if proxyURL == nil {
		return nil
	}

	scheme := strings.ToLower(proxyURL.Scheme)
	switch scheme {
	case "http", "https":
		transport.Proxy = http.ProxyURL(proxyURL)
		return nil

	case "socks5", "socks5h":
		dialer, err := proxy.FromURL(proxyURL, proxy.Direct)
		if err != nil {
			return fmt.Errorf("create socks5 dialer: %w", err)
		}
		// 优先使用支持 context 的 DialContext，以支持请求取消和超时
		if contextDialer, ok := dialer.(proxy.ContextDialer); ok {
			transport.DialContext = contextDialer.DialContext
		} else {
			// 回退路径：如果 dialer 不支持 ContextDialer，则包装为简单的 DialContext
			// 注意：此回退不支持请求取消和超时控制
			transport.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
				return dialer.Dial(network, addr)
			}
		}
		return nil

	default:
		return fmt.Errorf("unsupported proxy scheme: %s", scheme)
	}
}

// MakeSOCKS5ContextDialer 把 SOCKS5 代理 URL 包装为 ContextDialer。
// 用于 chain 接入 TLS 指纹路径——TLS-FP dialer 用 WithParentDialer 接受这种 dialer。
func MakeSOCKS5ContextDialer(u *url.URL) (proxy.ContextDialer, error) {
	d, err := proxy.FromURL(u, proxy.Direct)
	if err != nil {
		return nil, err
	}
	if cd, ok := d.(proxy.ContextDialer); ok {
		return cd, nil
	}
	return contextDialerFunc(func(_ context.Context, network, addr string) (net.Conn, error) {
		return d.Dial(network, addr)
	}), nil
}

// MakeHTTPConnectContextDialer 把 HTTP CONNECT 代理 URL 包装为 ContextDialer。
// 复用 chain_dialer.go 的 makeHopDialer 逻辑（同包可见，无需暴露 makeHopDialer 本身）。
func MakeHTTPConnectContextDialer(u *url.URL) (proxy.ContextDialer, error) {
	return makeHopDialer(u, &netDialerCtx{})
}

type contextDialerFunc func(ctx context.Context, network, addr string) (net.Conn, error)

func (f contextDialerFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}

// ConfigureTransportProxyChain 在 parent 非 nil 时把 transport 设为"经 parent 后再经 exit"
// 的链式 dialer；parent 为 nil 时退化为单跳 ConfigureTransportProxy。
//
// 参数：
//   - transport: 要配置的 http.Transport
//   - parent: 翻墙代理 URL（链式跳板的第一跳）；nil 表示无链式
//   - exit:   出口代理 URL（最终代理）；nil 且 parent 也 nil 时为直连
//
// 行为矩阵：
//   - parent=nil, exit=nil  → 直连（transport 不变）
//   - parent=nil, exit=set  → 单跳（等价于 ConfigureTransportProxy）
//   - parent=set, exit=nil  → 仅经 parent（不暴露的边缘场景，保留兜底）
//   - parent=set, exit=set  → 链式：transport.DialContext 接管，transport.Proxy 必须为 nil
//
// 链式启用时禁用 transport.Proxy 是关键——否则 Go 的 http 客户端会用 transport.Proxy
// 走自带的单跳逻辑，跳过我们的 ChainDialer。
func ConfigureTransportProxyChain(transport *http.Transport, parent, exit *url.URL) error {
	if parent == nil {
		return ConfigureTransportProxy(transport, exit)
	}
	if exit == nil {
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
