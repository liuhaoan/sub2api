<template>
  <div class="rounded-md border border-gray-200 p-3 dark:border-dark-600">
    <label class="flex items-start gap-2 text-sm">
      <input
        type="checkbox"
        :checked="modelValue"
        class="mt-0.5 h-4 w-4 cursor-pointer rounded border-gray-300 text-primary-600 focus:ring-primary-500"
        @change="onChange"
      />
      <span>
        <span class="font-medium text-gray-800 dark:text-gray-100">{{ t('admin.proxies.chainProxy.viaToggleLabel') }}</span>
        <span class="ml-1 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.proxies.chainProxy.viaToggleHelp') }}</span>
      </span>
    </label>
    <p class="mt-2 text-xs">
      <span v-if="globalEnabled" class="text-gray-500 dark:text-gray-400">
        {{ t('admin.proxies.chainProxy.viaToggleGlobalEnabled', { scheme: globalScheme || '', host: globalHost || '', port: globalPort || 0 }) }}
        <template v-if="!t('admin.proxies.chainProxy.viaToggleGlobalEnabled', { scheme: globalScheme || '', host: globalHost || '', port: globalPort || 0 }).includes(globalScheme || '')">
          <span class="sr-only">{{ globalScheme }}://{{ globalHost }}:{{ globalPort }}</span>
        </template>
      </span>
      <span v-else class="text-amber-600 dark:text-amber-400">
        {{ t('admin.proxies.chainProxy.viaToggleGlobalDisabled') }}
      </span>
    </p>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

defineProps<{
  modelValue: boolean
  globalEnabled: boolean
  globalScheme?: string
  globalHost?: string
  globalPort?: number
}>()

const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>()

function onChange(ev: Event) {
  emit('update:modelValue', (ev.target as HTMLInputElement).checked)
}
</script>
