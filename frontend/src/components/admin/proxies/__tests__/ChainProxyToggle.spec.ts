import { mount } from '@vue/test-utils'
import { describe, it, expect, vi } from 'vitest'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, any>) => {
      if (params) {
        return Object.entries(params).reduce(
          (s, [k, v]) => s.replace(`{${k}}`, String(v)),
          key,
        )
      }
      return key
    },
  }),
}))

import ChainProxyToggle from '@/components/admin/proxies/ChainProxyToggle.vue'

describe('ChainProxyToggle', () => {
  it('显示全局已启用提示与 host:port', () => {
    const w = mount(ChainProxyToggle, {
      props: {
        modelValue: true,
        globalEnabled: true,
        globalScheme: 'socks5',
        globalHost: '127.0.0.1',
        globalPort: 7890,
      },
    })
    expect(w.text()).toContain('socks5')
    expect(w.text()).toContain('127.0.0.1')
    expect(w.text()).toContain('7890')
  })

  it('显示全局未启用提示', () => {
    const w = mount(ChainProxyToggle, {
      props: { modelValue: false, globalEnabled: false },
    })
    expect(w.text()).toContain('viaToggleGlobalDisabled')
  })

  it('emits update:modelValue', async () => {
    const w = mount(ChainProxyToggle, {
      props: {
        modelValue: false,
        globalEnabled: true,
        globalScheme: 'socks5',
        globalHost: 'h',
        globalPort: 1,
      },
    })
    const cb = w.find('input[type=checkbox]')
    await cb.setValue(true)
    expect(w.emitted('update:modelValue')?.[0]).toEqual([true])
  })
})
