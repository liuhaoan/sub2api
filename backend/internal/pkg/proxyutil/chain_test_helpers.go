//go:build unit || e2e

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

// startMockHTTPConnect 起一个本地 HTTP CONNECT 代理；记录每条 CONNECT 的目标。
// 返回 host:port、目标 chan、关闭函数。
func startMockHTTPConnect(t *testing.T) (addr string, targets <-chan string, closeFn func()) {
	return startMockHTTPConnectWithAuth(t, "")
}

// startMockHTTPConnectWithAuth 起一个本地 HTTP CONNECT 代理，可选 Proxy-Authorization 校验。
// expectAuthHeader 为空时跳过认证；否则要求请求头 Proxy-Authorization 完全匹配。
func startMockHTTPConnectWithAuth(t *testing.T, expectAuthHeader string) (addr string, targets <-chan string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ch := make(chan string, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleConnectWithAuth(c, ch, expectAuthHeader)
		}
	}()
	return ln.Addr().String(), ch, func() { _ = ln.Close() }
}

func handleConnect(c net.Conn, targets chan<- string) {
	handleConnectWithAuth(c, targets, "")
}

func handleConnectWithAuth(c net.Conn, targets chan<- string, expectAuth string) {
	defer c.Close()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil || req.Method != http.MethodConnect {
		return
	}
	if expectAuth != "" {
		if req.Header.Get("Proxy-Authorization") != expectAuth {
			_, _ = c.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\n\r\n"))
			return
		}
	}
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

// startMockSOCKS5 起一个本地最小 SOCKS5 代理（无认证、仅 CONNECT、IPv4/IPv6/域名）。
func startMockSOCKS5(t *testing.T) (addr string, targets <-chan string, closeFn func()) {
	return startMockSOCKS5WithAuth(t, "", "")
}

// startMockSOCKS5WithAuth 起一个本地 SOCKS5 代理，optional user/pass auth。
// expectUser/expectPass 都为空时退化为 no-auth；否则强制要求 RFC 1929 user/pass 子协商
// 且凭据完全匹配，否则拒绝连接。
func startMockSOCKS5WithAuth(t *testing.T, expectUser, expectPass string) (addr string, targets <-chan string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ch := make(chan string, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleSOCKS5WithAuth(c, ch, expectUser, expectPass)
		}
	}()
	return ln.Addr().String(), ch, func() { _ = ln.Close() }
}

func handleSOCKS5(c net.Conn, targets chan<- string) {
	handleSOCKS5WithAuth(c, targets, "", "")
}

func handleSOCKS5WithAuth(c net.Conn, targets chan<- string, expectUser, expectPass string) {
	defer c.Close()
	buf := make([]byte, 262)
	if _, err := io.ReadFull(c, buf[:2]); err != nil {
		return
	}
	if buf[0] != 0x05 {
		return
	}
	nMethods := int(buf[1])
	if _, err := io.ReadFull(c, buf[:nMethods]); err != nil {
		return
	}
	requireAuth := expectUser != "" || expectPass != ""
	if requireAuth {
		// 必须协商 user/pass auth (0x02)
		if _, err := c.Write([]byte{0x05, 0x02}); err != nil {
			return
		}
		// 读子协商：VER(1) ULEN(1) UNAME(ULEN) PLEN(1) PASSWD(PLEN)
		if _, err := io.ReadFull(c, buf[:2]); err != nil {
			return
		}
		if buf[0] != 0x01 {
			return
		}
		ulen := int(buf[1])
		if _, err := io.ReadFull(c, buf[:ulen]); err != nil {
			return
		}
		gotUser := string(buf[:ulen])
		if _, err := io.ReadFull(c, buf[:1]); err != nil {
			return
		}
		plen := int(buf[0])
		if _, err := io.ReadFull(c, buf[:plen]); err != nil {
			return
		}
		gotPass := string(buf[:plen])
		if gotUser != expectUser || gotPass != expectPass {
			_, _ = c.Write([]byte{0x01, 0x01}) // auth failed
			return
		}
		_, _ = c.Write([]byte{0x01, 0x00}) // auth ok
	} else {
		if _, err := c.Write([]byte{0x05, 0x00}); err != nil {
			return
		}
	}
	if _, err := io.ReadFull(c, buf[:4]); err != nil {
		return
	}
	if buf[1] != 0x01 {
		return
	} // 仅 CONNECT
	var host string
	switch buf[3] {
	case 0x01:
		if _, err := io.ReadFull(c, buf[:4]); err != nil {
			return
		}
		host = net.IP(buf[:4]).String()
	case 0x03:
		if _, err := io.ReadFull(c, buf[:1]); err != nil {
			return
		}
		ln := int(buf[0])
		if _, err := io.ReadFull(c, buf[:ln]); err != nil {
			return
		}
		host = string(buf[:ln])
	case 0x04:
		if _, err := io.ReadFull(c, buf[:16]); err != nil {
			return
		}
		host = net.IP(buf[:16]).String()
	default:
		return
	}
	if _, err := io.ReadFull(c, buf[:2]); err != nil {
		return
	}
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

// startEchoServer 起一个最小 echo TCP 服务器。
func startEchoServer(t *testing.T) (host string, port int, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { defer c.Close(); _, _ = io.Copy(c, c) }(c)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port, func() { _ = ln.Close() }
}
