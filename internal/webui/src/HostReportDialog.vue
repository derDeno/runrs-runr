<script setup lang="ts">
import type { Host } from './api'
import { t } from './store'
import HostReport from './HostReport.vue'
import SettingsDialog from './SettingsDialog.vue'

defineProps<{ host: Host }>()
defineEmits<{ close: [] }>()
</script>
<template>
  <SettingsDialog v-if="host.report" :title="t('Details') + ' (' + host.name + ')'" @close="$emit('close')">
    <p v-if="host.CleanupBlocked" role="status">{{ t('New jobs blocked until cleanup is confirmed.') }}</p>
    <HostReport
      :report="host.report"
      :runner-report-fresh="host.Fresh && host.RunnerReportFresh"
      :last-seen="host.last_seen"
      :offline-since="host.RunnerOfflineSince"
    />
  </SettingsDialog>
</template>
