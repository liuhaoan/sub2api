import { describe, it, expect, vi, beforeEach } from 'vitest'
import { apiClient } from '@/api/client'
import { chainProxyAPI } from '@/api/admin/chainProxy'

vi.mock('@/api/client', () => ({
  apiClient: { get: vi.fn(), put: vi.fn(), post: vi.fn() },
}))

describe('chainProxyAPI', () => {
  beforeEach(() => { vi.clearAllMocks() })

  it('get 调用 GET /admin/proxies/chain', async () => {
    (apiClient.get as any).mockResolvedValue({ data: { enabled: false, protocol: '', host: '', port: 0, username: '', has_password: false } })
    const cfg = await chainProxyAPI.get()
    expect(apiClient.get).toHaveBeenCalledWith('/admin/proxies/chain')
    expect(cfg.enabled).toBe(false)
  })

  it('update 调用 PUT 并透传 password 三态', async () => {
    (apiClient.put as any).mockResolvedValue({ data: { enabled: true, protocol: 'socks5', host: '127.0.0.1', port: 7890, username: 'u', has_password: true } })
    await chainProxyAPI.update({ enabled: true, protocol: 'socks5', host: '127.0.0.1', port: 7890, password: null, clear_password: true })
    expect(apiClient.put).toHaveBeenCalledWith('/admin/proxies/chain', expect.objectContaining({ clear_password: true, password: null }))
  })

  it('test 调用 POST /admin/proxies/chain/test', async () => {
    (apiClient.post as any).mockResolvedValue({ data: { success: true, message: 'OK', latency_ms: 12, ip_address: '1.2.3.4' } })
    const r = await chainProxyAPI.test({ enabled: true, protocol: 'socks5', host: '127.0.0.1', port: 7890 })
    expect(apiClient.post).toHaveBeenCalledWith('/admin/proxies/chain/test', expect.any(Object))
    expect(r.success).toBe(true)
  })
})
