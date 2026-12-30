<script setup lang="ts">
import InputText from 'primevue/inputtext'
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
          <InputText
            name="controller_origin"
            type="url"
            placeholder="https://ci.example.net"
            :model-value="page.WebhookOrigin"
          />
          <small>{{ t('Used for GitHub webhooks and, by default, the admin interface.') }}</small>
        </label>
        <label>
          {{ t('Agent HTTPS address') }}
          <InputText
            name="agent_origin"
            type="url"
            placeholder="https://192.168.1.20:8082"
            :model-value="page.AgentOrigin"
          />
          <small>
            {{
              t('Use the controller’s LAN IP and published port, or a hostname reachable by the agents.')
            }}
          </small>
        </label>
        <label>
          {{ t('Default runner slots per Linux host') }}
          <InputText
            name="parallel"
            type="number"
            min="1"
            max="64"
            required
            :model-value="String(page.Parallel)"
          />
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
            <InputText
              name="admin_origin"
              :disabled="access !== 'separate'"
              type="url"
              placeholder="https://ci-admin.example.net"
              :model-value="page.AdminOrigin"
            />
          </label>
        </div>
      </details>
      <ActionButton name="action" value="network">{{ t('Save network') }}</ActionButton>
    </form>
  </section>
</template>
