<script setup lang="ts">
import ActionButton from './ActionButton.vue'
import ExternalLink from './ExternalLink.vue'
import { t } from './store'
import type { Config } from './api'
import { computed, ref } from 'vue'

const { page } = defineProps<{ page: Config }>()
const platform = ref(page.Host.Platform || 'linux-amd64')
const mac = computed(() => platform.value === 'darwin-arm64')
const selected = (key: string) => page.Host.Profiles?.includes(key) ?? false
const general = ref(!page.HostName || selected('general'))
</script>
<template>
  <section id="hosts">
    <h2>{{ t('Runner hosts') }}</h2>
    <ul v-if="Object.keys(page.Hosts ?? {}).length">
      <li v-for="(host, name) in page.Hosts" :key="name">
        <h3>{{ name }}</h3>
        <p class="items">
          <span>{{ host.Platform }}</span>
          <span v-for="profile in host.Profiles" :key="profile">{{ profile }}</span>
        </p>
        <form method="post" action="/admin/configuration">
          <input type="hidden" name="name" :value="name" />
          <div class="inline">
            <ActionButton name="action" value="bundle">{{ t('Download enrollment bundle') }}</ActionButton>
            <RouterLink
              class="button secondary"
              :to="{ path: '/admin/configuration', query: { section: 'hosts', host: name }, hash: '#edit' }"
            >
              {{ t('Edit host') }}
            </RouterLink>
          </div>
        </form>
      </li>
    </ul>
    <details id="edit" :open="!!page.HostName || !Object.keys(page.Hosts ?? {}).length || page.NoticeError">
      <summary>
        {{ page.HostName ? t('Edit host') + ' (' + page.HostName + ')' : t('Configure a host') }}
      </summary>
      <form method="post" action="/admin/configuration">
        <div class="grid">
          <label>
            {{ t('Host name') }}
            <input
              name="name"
              required
              pattern="[a-z0-9][a-z0-9\-]{0,47}"
              placeholder="linux-01"
              :value="page.HostName"
              :readonly="!!page.HostName"
            />
          </label>
          <label>
            {{ t('Platform') }}
            <select name="platform" v-model="platform">
              <option value="linux-amd64">Linux x64</option>
              <option value="linux-arm64">Linux ARM64</option>
              <option value="darwin-arm64">macOS Apple silicon</option>
            </select>
          </label>
        </div>
        <fieldset>
          <legend>{{ t('Runner profiles') }}</legend>
          <label class="check">
            <input
              type="checkbox"
              name="profiles"
              value="linux"
              :checked="selected('linux')"
              :disabled="mac"
            />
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
              :checked="page.Host.TrustedDocker"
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
              <input
                :name="'account_' + item.id"
                placeholder="rr-ci"
                :value="page.Host.Accounts?.[item.id]"
              />
            </label>
          </template>
        </details>
        <div class="inline">
          <ActionButton name="action" value="host">{{ t('Save host') }}</ActionButton>
          <RouterLink v-if="page.HostName" to="/admin/configuration?section=hosts">
            {{ t('Cancel') }}
          </RouterLink>
        </div>
      </form>
    </details>
    <p>
      {{ t('Transfer the bundle to the host, extract it, and run') }}
      <code>sudo sh install.sh AGENT_ARCHIVE</code>
      {{ t('with the matching') }}
      <ExternalLink href="https://github.com/derDeno/runrs-runr/releases">
        {{ t('agent release asset') }}
      </ExternalLink>
      .
      {{
        t(
          'On macOS, pass the matching runner archive and the path to a prepared Apple silicon Flutter SDK as two further arguments. Install and initialize Xcode on the Mac before running the installer.',
        )
      }}
    </p>
    <p>
      {{
        t(
          'The enrollment code is valid for 15 minutes. Compare the fingerprint with the agent log and approve it in',
        )
      }}
      <RouterLink to="/admin/hosts">Hosts</RouterLink>
      .
    </p>
  </section>
</template>
