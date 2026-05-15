/**
 * Chain Proxy Store
 * 全局缓存翻墙代理链配置；init 幂等（多次调用只拉一次）
 */

import { defineStore } from 'pinia'
import { chainProxyAPI, type ChainProxyConfig, type ChainProxyUpdatePayload } from '@/api/admin/chainProxy'

const EMPTY: ChainProxyConfig = {
  enabled: false,
  protocol: '',
  host: '',
  port: 0,
  username: '',
  has_password: false,
}

interface State {
  config: ChainProxyConfig
  loaded: boolean
  loading: boolean
  error: string | null
}

export const useChainProxyStore = defineStore('chainProxy', {
  state: (): State => ({
    config: { ...EMPTY },
    loaded: false,
    loading: false,
    error: null,
  }),
  actions: {
    async init(): Promise<void> {
      if (this.loaded || this.loading) return
      await this.refresh()
    },
    async refresh(): Promise<void> {
      this.loading = true
      this.error = null
      try {
        this.config = await chainProxyAPI.get()
        this.loaded = true
      } catch (err) {
        this.error = err instanceof Error ? err.message : String(err)
      } finally {
        this.loading = false
      }
    },
    async save(payload: ChainProxyUpdatePayload): Promise<void> {
      this.config = await chainProxyAPI.update(payload)
    },
  },
})
