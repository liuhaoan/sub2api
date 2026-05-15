/**
 * Admin Chain Proxy API endpoints
 * Handles the outbound proxy chain configuration for upstream requests
 */

import { apiClient } from '../client'

export type ChainProxyProtocol = '' | 'http' | 'https' | 'socks5' | 'socks5h'

export interface ChainProxyConfig {
  enabled: boolean
  protocol: ChainProxyProtocol
  host: string
  port: number
  username: string
  has_password: boolean
}

export interface ChainProxyUpdatePayload {
  enabled: boolean
  protocol?: ChainProxyProtocol
  host?: string
  port?: number
  username?: string
  password?: string | null
  clear_password?: boolean
}

export interface ChainProxyTestResult {
  success: boolean
  message: string
  latency_ms: number
  ip_address?: string
}

export const chainProxyAPI = {
  async get(): Promise<ChainProxyConfig> {
    const { data } = await apiClient.get<ChainProxyConfig>('/admin/proxies/chain')
    return data
  },
  async update(payload: ChainProxyUpdatePayload): Promise<ChainProxyConfig> {
    const { data } = await apiClient.put<ChainProxyConfig>('/admin/proxies/chain', payload)
    return data
  },
  async test(payload: Partial<ChainProxyUpdatePayload>): Promise<ChainProxyTestResult> {
    const { data } = await apiClient.post<ChainProxyTestResult>('/admin/proxies/chain/test', payload)
    return data
  },
}

export default chainProxyAPI
