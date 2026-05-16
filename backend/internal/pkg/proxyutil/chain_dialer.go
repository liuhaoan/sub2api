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

// ChainDialer 返回一个 ContextDialer：先经 parent，再经 exit，最终拨到目标 host:port。
// 支持 parent/exit 各为 http|https|socks5|socks5h 的 4×4 组合。
func ChainDialer(parent, exit *url.URL) (proxy.ContextDialer, error) {
	if parent == nil {
		return nil, fmt.Errorf("chain dialer: parent is nil")
	}
	if exit == nil {
		return nil, fmt.Errorf("chain dialer: exit is nil")
	}
	if !isSupportedScheme(parent.Scheme) {
		return nil, fmt.Errorf("chain dialer: unsupported parent scheme: %s", parent.Scheme)
	}
	if !isSupportedScheme(exit.Scheme) {
		return nil, fmt.Errorf("chain dialer: unsupported exit scheme: %s", exit.Scheme)
	}
	parentDialer, err := makeHopDialer(parent, &netDialerCtx{})
	if err != nil {
		return nil, fmt.Errorf("chain dialer: parent: %w", err)
	}
	exitDialer, err := makeHopDialer(exit, parentDialer)
	if err != nil {
		return nil, fmt.Errorf("chain dialer: exit: %w", err)
	}
	return exitDialer, nil
}

func isSupportedScheme(s string) bool {
	switch strings.ToLower(s) {
	case "http", "https", "socks5", "socks5h":
		return true
	}
	return false
}

// makeHopDialer 构造经过单跳 proxy(hop) 的 ContextDialer，inner 用于拨向 hop 自身。
func makeHopDialer(hop *url.URL, inner proxy.ContextDialer) (proxy.ContextDialer, error) {
	switch strings.ToLower(hop.Scheme) {
	case "socks5", "socks5h":
		return &socks5HopDialer{hop: hop, inner: inner}, nil
	case "http", "https":
		return &httpConnectDialer{hop: hop, inner: inner, useTLS: strings.EqualFold(hop.Scheme, "https")}, nil
	}
	return nil, fmt.Errorf("makeHopDialer: unsupported scheme: %s", hop.Scheme)
}

// netDialerCtx 是 ContextDialer 的最简 net.Dialer 包装，作为最外层的"直连"使用。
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
	if err != nil {
		return nil, fmt.Errorf("http hop dial: %w", err)
	}
	if d.useTLS {
		host, _, _ := net.SplitHostPort(d.hop.Host)
		if host == "" {
			host = d.hop.Host
		}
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
	if err != nil {
		return nil, fmt.Errorf("socks5 hop dial: %w", err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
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
		if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
			return err
		}
		var resp [2]byte
		if _, err := io.ReadFull(c, resp[:]); err != nil {
			return err
		}
		if resp[0] != 0x05 || resp[1] != 0x00 {
			return fmt.Errorf("socks5 no-auth refused: %v", resp)
		}
		return nil
	}
	if _, err := c.Write([]byte{0x05, 0x02, 0x00, 0x02}); err != nil {
		return err
	}
	var resp [2]byte
	if _, err := io.ReadFull(c, resp[:]); err != nil {
		return err
	}
	if resp[0] != 0x05 {
		return fmt.Errorf("socks5 auth-method select: unexpected VER %d", resp[0])
	}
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
		if _, err := c.Write(buf); err != nil {
			return err
		}
		var ar [2]byte
		if _, err := io.ReadFull(c, ar[:]); err != nil {
			return err
		}
		if ar[1] != 0x00 {
			return fmt.Errorf("socks5 auth failed")
		}
		return nil
	}
	return fmt.Errorf("socks5 auth method unsupported: %d", resp[1])
}

func socks5Connect(c net.Conn, addr string) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return err
	}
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
		if len(host) > 255 {
			return fmt.Errorf("hostname too long")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	pb := make([]byte, 2)
	binary.BigEndian.PutUint16(pb, uint16(port))
	req = append(req, pb...)
	if _, err := c.Write(req); err != nil {
		return err
	}
	header := make([]byte, 4)
	if _, err := io.ReadFull(c, header); err != nil {
		return err
	}
	if header[0] != 0x05 {
		return fmt.Errorf("socks5 connect: unexpected VER %d", header[0])
	}
	if header[1] != 0x00 {
		return fmt.Errorf("socks5 connect rep=%d", header[1])
	}
	var skip int
	switch header[3] {
	case 0x01:
		skip = 4
	case 0x03:
		var ln [1]byte
		if _, err := io.ReadFull(c, ln[:]); err != nil {
			return err
		}
		skip = int(ln[0])
	case 0x04:
		skip = 16
	default:
		return fmt.Errorf("socks5 unknown atyp=%d", header[3])
	}
	skipBuf := make([]byte, skip+2)
	_, err = io.ReadFull(c, skipBuf)
	return err
}
