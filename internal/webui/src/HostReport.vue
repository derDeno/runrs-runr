<script setup lang="ts">
import { t, useUI } from './store'
import { build, type Report } from './api'
import OnlineBadge from './OnlineBadge.vue'

defineProps<{ report: Report; runnerReportFresh: boolean; lastSeen?: string; offlineSince?: string }>()
const ui = useUI()
const units = ['B', 'kB', 'MB', 'GB', 'TB', 'PB']

function formatBytes(bytes: number) {
  let unit = 0
  while (bytes >= 1000 && unit < units.length - 1) {
    bytes /= 1000
    unit++
  }
  return bytes.toLocaleString(ui.lang, { maximumFractionDigits: 1 }) + ' ' + units[unit]
}
</script>
<template>
  <p class="items">
    <span>{{ report.resources.os }} / {{ report.resources.arch }}</span>
    <span>{{ report.resources.cpus }} CPUs</span>
    <span
      v-if="report.resources.free_ram_bytes != null"
      :title="report.resources.free_ram_bytes.toLocaleString(ui.lang) + ' B'"
    >
      {{ formatBytes(report.resources.free_ram_bytes) }} {{ t('available RAM') }}
    </span>
    <span v-if="report.resources.parallel">{{ report.resources.parallel }} {{ t('agent slots') }}</span>
  </p>
  <template v-if="report.inventory">
    <p>
      {{ t('Agent build') }}
      <code>{{ build(report.inventory.agent) }}</code>
    </p>
    <ul>
      <li v-for="(runner, profile) in report.inventory.runners" :key="profile" class="items">
        <strong>{{ profile }}</strong>
        <template v-if="runner.image">
          <code>{{ runner.image }}</code>
          <template v-if="runner.image_id">
            <span>
              {{ t('Image build') }}
              <code>{{ build(runner.image_build) }}</code>
            </span>
            <code>{{ runner.image_id }}</code>
          </template>
          <span v-else>{{ t('Local image unavailable') }}</span>
        </template>
        <span>
          {{ t('GitHub runner') }}
          <code v-if="runner.github_runner">{{ runner.github_runner }}</code>
          <template v-else>{{ t('unknown') }}</template>
        </span>
      </li>
    </ul>
  </template>
  <p v-else>{{ t('Agent and runner versions are unavailable.') }}</p>
  <p v-if="report.resources.toolchain_error">{{ report.resources.toolchain_error }}</p>
  <ul v-if="report.resources.toolchains">
    <li v-for="(version, tool) in report.resources.toolchains" :key="tool" class="items">
      <span>{{ tool }}</span>
      <span>{{ version }}</span>
    </li>
  </ul>
  <ul>
    <li v-for="disk in report.resources.disks" :key="disk.path" class="items">
      <code>{{ disk.path }}</code>
      <span :title="disk.free_bytes.toLocaleString(ui.lang) + ' B'">
        {{ formatBytes(disk.free_bytes) }} {{ t('free') }}
      </span>
    </li>
    <li
      v-for="status in report.statuses?.filter((s) => !['cleaned', 'rejected'].includes(s.phase))"
      :key="status.id"
      class="items"
    >
      <RouterLink :to="{ path: '/admin/runner', query: { id: status.id } }">{{ status.id }}</RouterLink>
      <OnlineBadge
        :online="runnerReportFresh && status.phase === 'running'"
        :last-seen="lastSeen"
        :offline-since="status.phase === 'running' ? offlineSince : undefined"
      />
      <span v-if="runnerReportFresh">{{ t(status.phase) }}</span>
      <span v-else>{{ t('Last reported phase') }} ({{ t(status.phase) }})</span>
      <span v-if="status.reason">{{ t(status.reason) }}</span>
    </li>
  </ul>
</template>
