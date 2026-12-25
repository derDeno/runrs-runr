<script setup lang="ts">
import { computed, ref } from 'vue'
import { t } from './store'
import type { Config } from './api'

const { page, name } = defineProps<{ page: Config; name: string }>()
const host = name ? (page.Hosts?.[name] ?? page.Host) : undefined
const platform = ref(host?.Platform || 'linux-amd64')
const mac = computed(() => platform.value === 'darwin-arm64')
const selected = (key: string) => host?.Profiles?.includes(key) ?? false
const general = ref(!name || selected('general'))

// The controller saves by name, so adding a duplicate would overwrite the existing host.
function validateName(event: Event) {
  const input = event.target as HTMLInputElement
  input.setCustomValidity(
    Object.hasOwn(page.Hosts ?? {}, input.value) ? t('This host already exists.') : '',
  )
}
</script>
<template>
  <div class="grid">
    <label>
      {{ t('Host name') }}
      <input
        name="name"
        required
        pattern="[a-z0-9][a-z0-9\-]{0,47}"
        placeholder="linux-01"
        :value="name"
        :readonly="!!name"
        :autofocus="!name"
        @input="validateName"
      />
    </label>
    <label>
      {{ t('Platform') }}
      <select :autofocus="!!name" name="platform" v-model="platform">
        <option value="linux-amd64">Linux x64</option>
        <option value="linux-arm64">Linux ARM64</option>
        <option value="darwin-arm64">macOS Apple silicon</option>
      </select>
    </label>
  </div>
  <fieldset>
    <legend>{{ t('Runner profiles') }}</legend>
    <label class="check">
      <input type="checkbox" name="profiles" value="linux" :checked="selected('linux')" :disabled="mac" />
      {{ t('Linux base') }}
    </label>
    <label class="check">
      <input type="checkbox" name="profiles" value="general" v-model="general" :disabled="mac" />
      General
    </label>
    <label class="check">
      <input
        type="checkbox"
        name="profiles"
        value="android"
        :checked="selected('android')"
        :disabled="platform !== 'linux-amd64'"
      />
      Android (Linux x64)
    </label>
    <label class="check">
      <input type="checkbox" name="profiles" value="macos" :checked="mac" :disabled="!mac" />
      macOS (Apple silicon)
    </label>
    <label class="check">
      <input
        type="checkbox"
        name="docker"
        value="true"
        :checked="host?.TrustedDocker"
        :disabled="mac || !general"
      />
      {{ t('Give trusted General jobs a private Docker daemon') }}
    </label>
  </fieldset>
  <details v-if="mac" open>
    <summary>{{ t('macOS CI accounts') }}</summary>
    <p>{{ t('Enter the local standard account for each organization this Mac should serve.') }}</p>
    <template v-for="app in page.Apps" :key="app.Name">
      <label v-for="item in app.Installations" :key="item.id">
        {{ item.organization }}
        <input :name="'account_' + item.id" placeholder="rr-ci" :value="host?.Accounts?.[item.id]" />
      </label>
    </template>
  </details>
</template>
