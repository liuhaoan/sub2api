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

// adminServiceStubChainAware 仅暴露本测试需要的方法；其余委托给 stubAdminService 零值。
// AdminService 是 interface，所以可以用 embedded 方式，不调用的方法触发 nil panic 时只要测试不走那条路即可。
// 本文件选择只 embed 接口，不依赖 stubAdminService，以保持独立可控。
type adminServiceStubChainAware struct {
	service.AdminService
	globalChainEnabled  bool
	lastCreate          *service.CreateProxyInput
	allCreates          []*service.CreateProxyInput
	testProxyResult     *service.ProxyTestResult
	checkQualityResult  *service.ProxyQualityCheckResult
}

func (s *adminServiceStubChainAware) GetChainProxyEnabled(_ context.Context) bool {
	return s.globalChainEnabled
}

func (s *adminServiceStubChainAware) CreateProxy(_ context.Context, in *service.CreateProxyInput) (*service.Proxy, error) {
	s.allCreates = append(s.allCreates, in)
	s.lastCreate = in

	// 模拟真实 CreateProxy：nil 时取全局默认并回填
	via := false
	if in.ViaChain != nil {
		via = *in.ViaChain
	} else {
		via = s.globalChainEnabled
		in.ViaChain = &via
	}
	return &service.Proxy{ID: int64(len(s.allCreates)), Name: in.Name, ViaChain: via}, nil
}

func (s *adminServiceStubChainAware) CheckProxyExists(_ context.Context, _ string, _ int, _, _ string) (bool, error) {
	return false, nil
}

func (s *adminServiceStubChainAware) TestProxy(_ context.Context, _ int64) (*service.ProxyTestResult, error) {
	if s.testProxyResult != nil {
		return s.testProxyResult, nil
	}
	return &service.ProxyTestResult{Success: true, Message: "ok"}, nil
}

func (s *adminServiceStubChainAware) CheckProxyQuality(_ context.Context, id int64) (*service.ProxyQualityCheckResult, error) {
	if s.checkQualityResult != nil {
		return s.checkQualityResult, nil
	}
	return &service.ProxyQualityCheckResult{ProxyID: id, Score: 95, Grade: "A"}, nil
}

func TestProxyHandler_Create_DefaultsViaChainFromGlobal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &adminServiceStubChainAware{globalChainEnabled: true}
	h := NewProxyHandler(stub)

	r := gin.New()
	r.POST("/admin/proxies", h.Create)
	body := []byte(`{"name":"p1","protocol":"http","host":"127.0.0.1","port":8080}`)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/admin/proxies", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, stub.lastCreate, "CreateProxy 应该被调用")
	require.NotNil(t, stub.lastCreate.ViaChain, "服务端兜底应该填入非 nil 默认值")
	require.True(t, *stub.lastCreate.ViaChain, "全局 chain enabled 时新代理默认 ViaChain=true")
}

func TestProxyHandler_Create_RespectsExplicitViaChainFalse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &adminServiceStubChainAware{globalChainEnabled: true}
	h := NewProxyHandler(stub)

	r := gin.New()
	r.POST("/admin/proxies", h.Create)
	body := []byte(`{"name":"p1","protocol":"http","host":"127.0.0.1","port":8080,"via_chain":false}`)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/admin/proxies", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, stub.lastCreate)
	require.NotNil(t, stub.lastCreate.ViaChain)
	require.False(t, *stub.lastCreate.ViaChain)
}

func TestProxyHandler_Test_ReportsChainedWhenEligible(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &adminServiceStubChainAware{globalChainEnabled: true}
	stub.testProxyResult = &service.ProxyTestResult{
		Success: true, IPAddress: "1.2.3.4", LatencyMs: 12, Chained: true,
	}
	h := NewProxyHandler(stub)
	r := gin.New()
	r.POST("/admin/proxies/:id/test", h.Test)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/admin/proxies/1/test", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"chained":true`)
}

func TestProxyHandler_Test_ReportsChainedFalseWhenNotEligible(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &adminServiceStubChainAware{globalChainEnabled: false}
	stub.testProxyResult = &service.ProxyTestResult{
		Success: true, IPAddress: "5.6.7.8", LatencyMs: 5, Chained: false,
	}
	h := NewProxyHandler(stub)
	r := gin.New()
	r.POST("/admin/proxies/:id/test", h.Test)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/admin/proxies/2/test", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"chained":false`)
}

func TestProxyHandler_CheckQuality_ReportsChainedWhenEligible(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &adminServiceStubChainAware{globalChainEnabled: true}
	stub.checkQualityResult = &service.ProxyQualityCheckResult{
		ProxyID: 3, Score: 90, Grade: "A", Chained: true,
	}
	h := NewProxyHandler(stub)
	r := gin.New()
	r.POST("/admin/proxies/:id/quality-check", h.CheckQuality)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/admin/proxies/3/quality-check", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"chained":true`)
}

func TestProxyHandler_BatchCreate_AppliesViaChainToAllItems(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &adminServiceStubChainAware{globalChainEnabled: false}
	h := NewProxyHandler(stub)

	r := gin.New()
	r.POST("/admin/proxies/batch", h.BatchCreate)
	body, _ := json.Marshal(map[string]any{
		"proxies": []map[string]any{
			{"protocol": "http", "host": "1.1.1.1", "port": 80, "via_chain": true},
			{"protocol": "http", "host": "1.1.1.2", "port": 80, "via_chain": true},
		},
	})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/admin/proxies/batch", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, stub.allCreates, 2)
	require.NotNil(t, stub.allCreates[0].ViaChain)
	require.True(t, *stub.allCreates[0].ViaChain)
	require.NotNil(t, stub.allCreates[1].ViaChain)
	require.True(t, *stub.allCreates[1].ViaChain)
}
