//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeChainSetting struct {
	cfg service.ChainProxyConfig
}

func (f *fakeChainSetting) GetChainProxy(_ context.Context) (*service.ChainProxyConfig, error) {
	c := f.cfg
	return &c, nil
}

func (f *fakeChainSetting) UpsertChainProxy(_ context.Context, in service.ChainProxyConfig, clearPassword bool) error {
	f.cfg.Enabled = in.Enabled
	f.cfg.Protocol = in.Protocol
	f.cfg.Host = in.Host
	f.cfg.Port = in.Port
	f.cfg.Username = in.Username
	switch {
	case clearPassword:
		f.cfg.Password = ""
	case in.Password != "":
		f.cfg.Password = in.Password
	}
	return nil
}

func TestChainProxyHandler_GET_HidesPassword(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stg := &fakeChainSetting{cfg: service.ChainProxyConfig{
		Enabled: true, Protocol: "socks5", Host: "127.0.0.1", Port: 7890, Password: "secret",
	}}
	h := newChainProxyHandlerWithPort(stg)
	r := gin.New()
	r.GET("/admin/proxies/chain", h.Get)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/admin/proxies/chain", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	require.NotContains(t, body, "secret", "GET 必须不回显明文 password")
	require.Contains(t, body, `"has_password":true`)
}

func TestChainProxyHandler_PUT_PasswordTriState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stg := &fakeChainSetting{cfg: service.ChainProxyConfig{
		Enabled: true, Protocol: "socks5", Host: "127.0.0.1", Port: 7890, Password: "old",
	}}
	h := newChainProxyHandlerWithPort(stg)
	r := gin.New()
	r.PUT("/admin/proxies/chain", h.Update)

	tests := []struct {
		name string
		body string
		want string
	}{
		{"omit", `{"enabled":true,"protocol":"socks5","host":"127.0.0.1","port":7890}`, "old"},
		{"clear_flag", `{"enabled":true,"protocol":"socks5","host":"127.0.0.1","port":7890,"clear_password":true}`, ""},
		{"set", `{"enabled":true,"protocol":"socks5","host":"127.0.0.1","port":7890,"password":"new"}`, "new"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stg.cfg.Password = "old" // reset
			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodPut, "/admin/proxies/chain", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, tc.want, stg.cfg.Password)
		})
	}
}

// rejectingChainSetting 模拟 SettingService 返回 BadRequest 的场景。
type rejectingChainSetting struct{ fakeChainSetting }

func (r *rejectingChainSetting) UpsertChainProxy(_ context.Context, _ service.ChainProxyConfig, _ bool) error {
	return service.ErrChainProxyIncomplete
}

func TestChainProxyHandler_PUT_RejectsIncomplete(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stg := &rejectingChainSetting{}
	h := newChainProxyHandlerWithPort(stg)
	r := gin.New()
	r.PUT("/admin/proxies/chain", h.Update)

	body, _ := json.Marshal(map[string]any{"enabled": true, "protocol": "socks5"})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPut, "/admin/proxies/chain", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	// SettingService 返回 BadRequest 类错误，response.ErrorFrom 应映射到 4xx
	require.GreaterOrEqual(t, w.Code, 400)
	require.Less(t, w.Code, 500)
}
