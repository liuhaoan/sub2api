import { setActivePinia, createPinia } from 'pinia'
import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('@/api/admin/chainProxy', () => ({
  chainProxyAPI: {
    get: vi.fn(),
    update: vi.fn(),
    test: vi.fn(),
  },
}))

import { chainProxyAPI } from '@/api/admin/chainProxy'
import { useChainProxyStore } from '@/stores/chainProxy'

describe('chainProxy store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('refresh 拉取并保存配置', async () => {
    (chainProxyAPI.get as any).mockResolvedValue({
      enabled: true, protocol: 'socks5', host: '127.0.0.1', port: 7890, username: 'u', has_password: true,
    })
    const store = useChainProxyStore()
    await store.refresh()
    expect(store.config.enabled).toBe(true)
    expect(store.config.host).toBe('127.0.0.1')
    expect(store.loaded).toBe(true)
  })

  it('init 只拉一次（多次调用幂等）', async () => {
    (chainProxyAPI.get as any).mockResolvedValue({
      enabled: false, protocol: '', host: '', port: 0, username: '', has_password: false,
    })
    const store = useChainProxyStore()
    await store.init()
    await store.init()
    expect(chainProxyAPI.get).toHaveBeenCalledTimes(1)
  })
})
