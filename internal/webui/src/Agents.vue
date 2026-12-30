<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Admin } from './api'
import { t } from './store'
import HostReportDialog from './HostReportDialog.vue'
import Icon from './Icon.vue'
import OnlineBadge from './OnlineBadge.vue'

const { page } = defineProps<{ page: Admin }>()
defineEmits<{ refresh: [] }>()
const selectedName = ref('')
const selected = computed(() => page.Hosts?.find((host) => host.name === selectedName.value))
watch(selected, (host) => {
  if (!host?.report) selectedName.value = ''
})
</script>
<template>
  <section v-if="!page.HasHosts">{{ t('The host listener is disabled.') }}</section>
  <div v-else class="table settings-table">
    <table :aria-label="t('Agents')">
      <thead>
        <tr>
          <th>{{ t('Host name') }}</th>
          <th>{{ t('Connection') }}</th>
          <th>{{ t('Agent build') }}</th>
          <th>{{ t('Runner profiles') }}</th>
          <th>{{ t('Agent slots') }}</th>
          <th>{{ t('Details') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="host in page.Hosts" :key="host.name">
          <td>
            <strong>{{ host.name }}</strong>
            <small v-if="host.report">
              {{ host.report.resources.os }} / {{ host.report.resources.arch }}
            </small>
            <small v-if="host.Draining">{{ t('Draining') }}</small>
          </td>
          <td :data-label="t('Connection')">
            <OnlineBadge
              v-if="host.last_seen"
              :online="host.Fresh"
              :offline-since="host.OfflineSince"
              :last-seen="host.last_seen"
            />
            <span v-else>{{ t('Awaiting first report') }}</span>
          </td>
          <td :data-label="t('Agent build')">
            <code v-if="host.report">{{ host.report.inventory?.agent?.version || t('unknown') }}</code>
            <span v-else>—</span>
          </td>
          <td :data-label="t('Runner profiles')">
            <div v-if="host.report?.resources.profiles?.length" class="items">
              <span v-for="profile in host.report.resources.profiles" :key="profile">{{ profile }}</span>
            </div>
            <span v-else>—</span>
          </td>
          <td :data-label="t('Agent slots')">{{ host.report?.resources.parallel ?? '—' }}</td>
          <td>
            <button
              v-if="host.report"
              type="button"
              class="secondary"
              aria-haspopup="dialog"
              :aria-label="t('Details') + ' (' + host.name + ')'"
              :title="t('Details')"
              @click="selectedName = host.name"
            >
              <Icon name="eye" />
            </button>
          </td>
        </tr>
        <tr v-if="!page.Hosts?.length">
          <td colspan="6">
            {{ t('No agents registered.') }}
            <RouterLink to="/admin/hosts">{{ t('Hosts') }}</RouterLink>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
  <HostReportDialog v-if="selected" :host="selected" @close="selectedName = ''" />
</template>
