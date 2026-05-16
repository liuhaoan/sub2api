package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// ChainProxySettingPort 是 handler 包内定义的最小接口，SettingService 自然满足。
// 用接口注入使 handler 不直依赖 *SettingService 这个大类型。
type ChainProxySettingPort interface {
	GetChainProxy(ctx context.Context) (*service.ChainProxyConfig, error)
	UpsertChainProxy(ctx context.Context, in service.ChainProxyConfig, clearPassword bool) error
}

// ChainProxyHandler 处理 /admin/proxies/chain 子路由。
type ChainProxyHandler struct {
	settings ChainProxySettingPort
}

// NewChainProxyHandler 构造 ChainProxyHandler（wire 注入入口，接受具体类型）。
func NewChainProxyHandler(s *service.SettingService) *ChainProxyHandler {
	return &ChainProxyHandler{settings: s}
}

// newChainProxyHandlerWithPort 供单测注入 fake 实现。
func newChainProxyHandlerWithPort(s ChainProxySettingPort) *ChainProxyHandler {
	return &ChainProxyHandler{settings: s}
}

type chainProxyDTO struct {
	Enabled     bool   `json:"enabled"`
	Protocol    string `json:"protocol"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	HasPassword bool   `json:"has_password"` // 不回显明文，只告知前端是否已存
}

type chainProxyUpdateRequest struct {
	Enabled       bool    `json:"enabled"`
	Protocol      string  `json:"protocol" binding:"omitempty,oneof=http https socks5 socks5h"`
	Host          string  `json:"host"`
	Port          int     `json:"port" binding:"omitempty,min=1,max=65535"`
	Username      string  `json:"username"`
	Password      *string `json:"password"`       // nil = 不改；非 nil 字符串 = 覆盖
	ClearPassword bool    `json:"clear_password"` // true = 清空（与 Password 二选一）
}

type chainProxyTestRequest struct {
	// 全部 omitempty；缺字段时回退到 DB 当前值
	Enabled  *bool   `json:"enabled"`
	Protocol string  `json:"protocol"`
	Host     string  `json:"host"`
	Port     int     `json:"port"`
	Username string  `json:"username"`
	Password *string `json:"password"`
}

type chainProxyTestResponse struct {
	Success   bool   `json:"success"`
	Message   string `json:"message"`
	LatencyMs int64  `json:"latency_ms"`
	IPAddress string `json:"ip_address,omitempty"`
}

// Get GET /admin/proxies/chain
func (h *ChainProxyHandler) Get(c *gin.Context) {
	cfg, err := h.settings.GetChainProxy(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, chainProxyDTO{
		Enabled:     cfg.Enabled,
		Protocol:    cfg.Protocol,
		Host:        cfg.Host,
		Port:        cfg.Port,
		Username:    cfg.Username,
		HasPassword: cfg.Password != "",
	})
}

// Update PUT /admin/proxies/chain
func (h *ChainProxyHandler) Update(c *gin.Context) {
	var req chainProxyUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid request: "+err.Error())
		return
	}
	in := service.ChainProxyConfig{
		Enabled:  req.Enabled,
		Protocol: req.Protocol,
		Host:     req.Host,
		Port:     req.Port,
		Username: req.Username,
	}
	if req.Password != nil {
		in.Password = *req.Password
	}
	if err := h.settings.UpsertChainProxy(c.Request.Context(), in, req.ClearPassword); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	cfg, _ := h.settings.GetChainProxy(c.Request.Context())
	response.Success(c, chainProxyDTO{
		Enabled:     cfg.Enabled,
		Protocol:    cfg.Protocol,
		Host:        cfg.Host,
		Port:        cfg.Port,
		Username:    cfg.Username,
		HasPassword: cfg.Password != "",
	})
}

// Test POST /admin/proxies/chain/test
func (h *ChainProxyHandler) Test(c *gin.Context) {
	var req chainProxyTestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid request: "+err.Error())
		return
	}
	stored, _ := h.settings.GetChainProxy(c.Request.Context())
	cfg := mergeChainProxyForTest(stored, req)
	if cfg.ParsedURL == nil {
		response.Success(c, chainProxyTestResponse{Success: false, Message: "chain proxy config incomplete"})
		return
	}
	start := time.Now()
	transport := &http.Transport{}
	if err := proxyutil.ConfigureTransportProxy(transport, cfg.ParsedURL); err != nil {
		response.Success(c, chainProxyTestResponse{Success: false, Message: err.Error()})
		return
	}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	httpReq, _ := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, "https://api.ipify.org/?format=json", nil)
	resp, err := client.Do(httpReq)
	if err != nil {
		response.Success(c, chainProxyTestResponse{Success: false, Message: err.Error()})
		return
	}
	defer resp.Body.Close()
	ip := readIPifyIP(resp)
	response.Success(c, chainProxyTestResponse{
		Success:   resp.StatusCode == http.StatusOK,
		Message:   resp.Status,
		LatencyMs: time.Since(start).Milliseconds(),
		IPAddress: ip,
	})
}

func mergeChainProxyForTest(stored *service.ChainProxyConfig, req chainProxyTestRequest) service.ChainProxyConfig {
	out := service.ChainProxyConfig{}
	if stored != nil {
		out = *stored
	}
	if req.Enabled != nil {
		out.Enabled = *req.Enabled
	}
	if req.Protocol != "" {
		out.Protocol = req.Protocol
	}
	if req.Host != "" {
		out.Host = req.Host
	}
	if req.Port > 0 {
		out.Port = req.Port
	}
	if req.Username != "" {
		out.Username = req.Username
	}
	if req.Password != nil {
		out.Password = *req.Password
	}
	out.Recompute()
	return out
}

func readIPifyIP(resp *http.Response) string {
	var body struct {
		IP string `json:"ip"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return ""
	}
	return body.IP
}
