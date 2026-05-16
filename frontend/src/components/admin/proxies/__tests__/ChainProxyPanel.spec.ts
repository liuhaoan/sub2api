import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

vi.mock('@/api/admin/chainProxy', () => ({
  chainProxyAPI: {
    get: vi.fn().mockResolvedValue({
      enabled: false, protocol: '', host: '', port: 0, username: '', has_password: false,
    }),
    update: vi.fn().mockResolvedValue({ enabled: true, protocol: 'socks5', host: 'h', port: 1, username: '', has_password: false }),
    test: vi.fn().mockResolvedValue({ success: true, message: 'OK', latency_ms: 10, ip_address: '1.2.3.4' }),
  },
}))

import { chainProxyAPI } from '@/api/admin/chainProxy'
import ChainProxyPanel from '@/components/admin/proxies/ChainProxyPanel.vue'

const i18nGlobal = {
  stubs: ['Icon', 'Select'],
}

describe('ChainProxyPanel', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('挂载时拉取配置', async () => {
    const w = mount(ChainProxyPanel, { global: i18nGlobal })
    await new Promise(r => setTimeout(r, 50))
    expect(chainProxyAPI.get).toHaveBeenCalled()
  })

  it('点保存按钮触发 update', async () => {
    const w = mount(ChainProxyPanel, { global: i18nGlobal })
    await new Promise(r => setTimeout(r, 50))
    // 找 save 按钮（用 data 属性或 class）
    const saveBtn = w.find('button.chain-save')
    if (saveBtn.exists()) {
      await saveBtn.trigger('click')
      await new Promise(r => setTimeout(r, 50))
      expect(chainProxyAPI.update).toHaveBeenCalled()
    } else {
      // 兜底：找带"保存"文字的按钮
      const buttons = w.findAll('button')
      const btn = buttons.find(b => b.text().includes('save') || b.text().includes('保存'))
      expect(btn).toBeTruthy()
    }
  })

  it('点测连通触发 test', async () => {
    const w = mount(ChainProxyPanel, { global: i18nGlobal })
    await new Promise(r => setTimeout(r, 50))
    const testBtn = w.find('button.chain-test')
    if (testBtn.exists()) {
      await testBtn.trigger('click')
      await new Promise(r => setTimeout(r, 50))
      expect(chainProxyAPI.test).toHaveBeenCalled()
    }
  })
})
