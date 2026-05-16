<template>
  <div class="rounded-lg border border-gray-200 bg-white shadow-sm dark:border-dark-600 dark:bg-dark-700">
    <button
      type="button"
      :aria-expanded="!collapsed"
      class="flex w-full cursor-pointer items-center justify-between rounded-lg p-4 text-left transition-colors hover:bg-gray-50 dark:hover:bg-dark-600"
      @click="toggleCollapsed"
    >
      <span class="flex items-center gap-2 text-sm font-medium text-gray-800 dark:text-gray-100">
        <span>{{ t('admin.proxies.chainProxy.title') }}</span>
        <span
          v-if="store.config.enabled"
          class="badge badge-primary"
        >{{ t('admin.proxies.chainProxy.enabled') }}</span>
        <span v-else class="badge badge-gray">{{ t('admin.proxies.chainProxy.disabled') }}</span>
      </span>
      <span class="flex items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
        <span>{{ collapsed ? t('admin.proxies.chainProxy.expand') : t('admin.proxies.chainProxy.collapse') }}</span>
        <svg
          class="h-4 w-4 transition-transform"
          :class="collapsed ? '' : 'rotate-180'"
          xmlns="http://www.w3.org/2000/svg"
          fill="none"
          viewBox="0 0 24 24"
          stroke-width="2"
          stroke="currentColor"
          aria-hidden="true"
        >
          <path stroke-linecap="round" stroke-linejoin="round" d="M19.5 8.25l-7.5 7.5-7.5-7.5" />
        </svg>
      </span>
    </button>

    <div v-if="!collapsed" class="space-y-3 border-t border-gray-200 px-4 py-3 dark:border-dark-600">
      <label class="flex items-center gap-2 text-sm text-gray-700 dark:text-gray-200">
        <input
          v-model="form.enabled"
          type="checkbox"
          class="chain-enabled h-4 w-4 cursor-pointer rounded border-gray-300 text-primary-600 focus:ring-primary-500"
        />
        <span>{{ t('admin.proxies.chainProxy.enableLabel') }}</span>
      </label>

      <div class="grid grid-cols-1 gap-3 md:grid-cols-4">
        <div>
          <label class="input-label">{{ t('admin.proxies.chainProxy.protocol') }}</label>
          <select v-model="form.protocol" class="input">
            <option value="">--</option>
            <option value="http">http</option>
            <option value="https">https</option>
            <option value="socks5">socks5</option>
            <option value="socks5h">socks5h</option>
          </select>
        </div>
        <div class="md:col-span-2">
          <label class="input-label">{{ t('admin.proxies.chainProxy.host') }}</label>
          <input v-model="form.host" type="text" class="input chain-host" />
        </div>
        <div>
          <label class="input-label">{{ t('admin.proxies.chainProxy.port') }}</label>
          <input
            v-model.number="form.port"
            type="number"
            min="1"
            max="65535"
            class="input chain-port"
          />
        </div>
      </div>

      <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
        <div>
          <label class="input-label">{{ t('admin.proxies.chainProxy.username') }}</label>
          <input v-model="form.username" type="text" class="input" />
        </div>
        <div>
          <label class="input-label">{{ t('admin.proxies.chainProxy.password') }}</label>
          <input
            v-model="passwordInput"
            :type="showPwd ? 'text' : 'password'"
            class="input"
            :placeholder="store.config.has_password ? t('admin.proxies.chainProxy.passwordPlaceholder') : ''"
          />
        </div>
      </div>

      <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.proxies.chainProxy.hint') }}</p>

      <div v-if="testResult" class="text-xs">
        <span v-if="testResult.success" class="text-green-600 dark:text-green-400">
          {{ t('admin.proxies.chainProxy.testSuccess', { ip: testResult.ip_address || '?', ms: testResult.latency_ms }) }}
        </span>
        <span v-else class="text-red-600 dark:text-red-400">
          {{ t('admin.proxies.chainProxy.testFailed', { msg: testResult.message }) }}
        </span>
      </div>

      <div class="flex justify-end gap-2">
        <button
          type="button"
          class="btn btn-secondary chain-test"
          :disabled="testing"
          @click="onTest"
        >
          {{ testing ? t('admin.proxies.chainProxy.testing') : t('admin.proxies.chainProxy.test') }}
        </button>
        <button
          type="button"
          class="btn btn-primary chain-save"
          :disabled="saving"
          @click="onSave"
        >
          {{ saving ? t('admin.proxies.chainProxy.saving') : t('admin.proxies.chainProxy.save') }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { reactive, ref, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useChainProxyStore } from '@/stores/chainProxy'
import { chainProxyAPI, type ChainProxyTestResult } from '@/api/admin/chainProxy'

const STORAGE_KEY = 'admin.proxies.chain.collapsed'

const { t } = useI18n()
const store = useChainProxyStore()
const collapsed = ref(localStorage.getItem(STORAGE_KEY) === '1')
const showPwd = ref(false)
const saving = ref(false)
const testing = ref(false)
const passwordInput = ref('')
const testResult = ref<ChainProxyTestResult | null>(null)

const form = reactive({
  enabled: false,
  protocol: '' as '' | 'http' | 'https' | 'socks5' | 'socks5h',
  host: '',
  port: 0,
  username: '',
})

function toggleCollapsed() {
  collapsed.value = !collapsed.value
  localStorage.setItem(STORAGE_KEY, collapsed.value ? '1' : '0')
}

function syncFormFromStore() {
  form.enabled = store.config.enabled
  form.protocol = store.config.protocol
  form.host = store.config.host
  form.port = store.config.port
  form.username = store.config.username
}

onMounted(async () => {
  await store.init()
  syncFormFromStore()
})

watch(() => store.config, syncFormFromStore, { deep: true })

async function onSave() {
  saving.value = true
  try {
    await store.save({
      enabled: form.enabled,
      protocol: form.protocol || undefined,
      host: form.host,
      port: form.port,
      username: form.username,
      password: passwordInput.value === '' ? null : passwordInput.value,
      clear_password: false,
    })
    passwordInput.value = ''
  } finally {
    saving.value = false
  }
}

async function onTest() {
  testing.value = true
  try {
    testResult.value = await chainProxyAPI.test({
      enabled: form.enabled,
      protocol: form.protocol || undefined,
      host: form.host,
      port: form.port,
      username: form.username,
      password: passwordInput.value === '' ? null : passwordInput.value,
    })
  } finally {
    testing.value = false
  }
}
</script>
