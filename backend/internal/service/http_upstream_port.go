package service

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
)

// HTTPUpstream 上游 HTTP 请求接口
// 用于向上游 API（Claude、OpenAI、Gemini 等）发送请求
type HTTPUpstream interface {
	// Do 执行 HTTP 请求（不启用 TLS 指纹）
	//
	// viaChain: 当全局翻墙代理启用时是否经链式跳板；false 始终直连出口。
	// 调用方根据 account.Proxy.ViaChain 推导（true ⇔ proxy != nil && proxy.ViaChain）。
	Do(req *http.Request, proxyURL string, viaChain bool, accountID int64, accountConcurrency int) (*http.Response, error)

	// DoWithTLS 执行带 TLS 指纹伪装的 HTTP 请求
	//
	// profile 参数:
	//   - nil: 不启用 TLS 指纹，行为与 Do 方法相同
	//   - non-nil: 使用指定的 Profile 进行 TLS 指纹伪装
	//
	// Profile 由调用方通过 TLSFingerprintProfileService 解析后传入，
	// 支持按账号绑定的数据库 profile 或内置默认 profile。
	//
	// viaChain: 同 Do。
	DoWithTLS(req *http.Request, proxyURL string, viaChain bool, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error)
}
