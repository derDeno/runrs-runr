<script setup lang="ts">
import ActionButton from './ActionButton.vue'
import { t } from './store'
import type { Config } from './api'
import { ref } from 'vue'

const { page } = defineProps<{ page: Config }>()
const access = ref(page.AdminAccess)
</script>
<template>
  <section id="network">
    <form method="post" action="/admin/configuration">
      <div class="grid">
        <label>
          {{ t('Controller HTTPS address') }}
          <input
            name="controller_origin"
            type="url"
            placeholder="https://ci.example.net"
            :value="page.WebhookOrigin"
          />
          <small>{{ t('Used for GitHub webhooks and, by default, the admin interface.') }}</small>
        </label>
        <label>
          {{ t('Agent HTTPS address') }}
          <input
            name="agent_origin"
            type="url"
            placeholder="https://192.168.1.20:8082"
            :value="page.AgentOrigin"
          />
          <small>
            {{
              t('Use the controller’s LAN IP and published port, or a hostname reachable by the agents.')
            }}
          </small>
        </label>
        <label>
          {{ t('Parallel jobs per Linux host') }}
          <select name="parallel" :value="page.Parallel">
            <option value="1">1</option>
            <option value="2">2</option>
          </select>
        </label>
      </div>
      <details :open="page.AdminAccess !== 'shared' || page.NoticeError">
        <summary>{{ t('Admin access') }}</summary>
        <div class="fields">
          <label>
            {{ t('Admin interface address') }}
            <select name="admin_access" v-model="access">
              <option value="shared">{{ t('Use controller HTTPS address') }}</option>
              <option value="direct">{{ t('Direct HTTP on the published port') }}</option>
              <option value="separate">{{ t('Use a separate HTTPS address') }}</option>
            </select>
          </label>
          <label class="admin-origin">
            {{ t('Separate admin HTTPS address') }}
            <input
              name="admin_origin"
              :disabled="access !== 'separate'"
              type="url"
              placeholder="https://ci-admin.example.net"
              :value="page.AdminOrigin"
            />
          </label>
        </div>
      </details>
      <ActionButton name="action" value="network">{{ t('Save network') }}</ActionButton>
    </form>
  </section>
</template>
