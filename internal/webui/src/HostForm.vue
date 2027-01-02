<script setup lang="ts">
import Checkbox from 'primevue/checkbox'
import InputText from 'primevue/inputtext'
import { computed, ref } from 'vue'
import { t } from './store'
import type { Config } from './api'

const { page, name } = defineProps<{ page: Config; name: string }>()
const host = name ? (page.Hosts?.[name] ?? page.Host) : undefined
const platform = ref(host?.Platform || 'linux-amd64')
const mac = computed(() => platform.value === 'darwin-arm64')
const preferred = ['linux', 'linux-setup', 'linux-docker', 'general', 'android']
const profiles = Object.keys(page.LinuxProfiles).sort((a, b) => preferred.indexOf(a) - preferred.indexOf(b))
const selected = ref([...(host?.Profiles ?? (name ? [] : ['linux']))])
const slots = ref(String(host?.Parallel || ''))
const total = computed(() => Number(slots.value) || page.Parallel || 1)
const limits = ref<Record<string, string>>(
  Object.fromEntries(
    profiles.map((key) => [key, String(Math.min(total.value, host?.ProfileSlots?.[key] || 1))]),
  ),
)
const supported = (key: string) =>
  !mac.value &&
  key in page.LinuxProfiles &&
  (!page.LinuxProfiles[key].AMD64Only || platform.value === 'linux-amd64')
const trusted = computed(() =>
  selected.value.some((key) => supported(key) && page.LinuxProfiles[key]?.Sudo),
)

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
      <InputText
        name="name"
        required
        pattern="[a-z0-9][a-z0-9\-]{0,47}"
        placeholder="linux-01"
        :model-value="name"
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
  <label v-if="!mac">
    {{ t('Runner slots') }}
    <InputText
      name="host_parallel"
      type="number"
      min="1"
      max="64"
      v-model="slots"
      :placeholder="t('Default') + ' (' + (page.Parallel || 1) + ')'"
    />
    <small>{{ t('All profiles share this limit. Leave it blank to use the network default.') }}</small>
  </label>
  <fieldset>
    <legend>{{ t('Runner profiles') }}</legend>
    <template v-for="profile in profiles" :key="profile">
      <div class="profile-limit">
        <label class="check">
          <Checkbox name="profiles" :value="profile" v-model="selected" :disabled="!supported(profile)" />
          <span>
            <code>rr-{{ profile }}</code>
            <small v-if="page.LinuxProfiles[profile].Docker">
              {{ t('sudo and private Docker daemon') }}
            </small>
            <small v-else-if="page.LinuxProfiles[profile].Sudo">{{ t('sudo for system packages') }}</small>
            <small v-else-if="page.LinuxProfiles[profile].AMD64Only">Linux x64</small>
            <small v-else>{{ t('No sudo or Docker daemon') }}</small>
          </span>
        </label>
        <label v-if="supported(profile) && selected.includes(profile)">
          {{ t('Max. runners') }}
          <InputText
            :name="'slots_' + profile"
            type="number"
            min="1"
            :max="total"
            :aria-label="t('Max. runners') + ' (' + profile + ')'"
            v-model="limits[profile]"
            required
          />
        </label>
      </div>
      <label
        v-if="
          supported(profile) &&
          selected.includes(profile) &&
          Number(limits[profile]) > page.Profiles?.[profile]?.parallel
        "
        class="check"
      >
        <Checkbox binary :name="'raise_' + profile" value="true" />
        {{ t('Raise the shared limit for this profile across all hosts') }}
        ({{ page.Profiles[profile].parallel }} → {{ limits[profile] }})
      </label>
    </template>
    <label class="check">
      <Checkbox binary name="profiles" value="macos" :model-value="mac" :disabled="!mac" />
      macOS (Apple silicon)
    </label>
    <small v-if="trusted">
      {{ t('Only allow trusted workflows to use passwordless sudo or a privileged Docker daemon.') }}
    </small>
  </fieldset>
  <details v-if="mac" open>
    <summary>{{ t('macOS CI accounts') }}</summary>
    <p>
      {{
        t(
          'Use a separate standard CI account for each organization. Keep these accounts signed out. This Mac runs one job at a time.',
        )
      }}
    </p>
    <template v-for="app in page.Apps" :key="app.Name">
      <label v-for="item in app.Installations" :key="item.id">
        {{ item.organization }}
        <InputText
          :name="'account_' + item.id"
          placeholder="rr-ci"
          :model-value="host?.Accounts?.[item.id]"
        />
      </label>
    </template>
  </details>
</template>
