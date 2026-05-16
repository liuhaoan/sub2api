//go:build e2e

package proxyutil

import "testing"

// StartMockSOCKS5ForE2E 暴露给 internal/integration 包的 e2e 测试用。
func StartMockSOCKS5ForE2E(t *testing.T) (string, <-chan string, func()) {
	return startMockSOCKS5(t)
}

// StartMockHTTPConnectForE2E 暴露给 e2e 测试用。
func StartMockHTTPConnectForE2E(t *testing.T) (string, <-chan string, func()) {
	return startMockHTTPConnect(t)
}

// StartEchoServerForE2E 暴露 echo server 给 e2e 测试。
func StartEchoServerForE2E(t *testing.T) (host string, port int, closeFn func()) {
	return startEchoServer(t)
}
