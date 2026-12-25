<script setup lang="ts">
import { t } from './store'
import { build, type Report } from './api'

defineProps<{ report: Report }>()
</script>
<template>
  <p class="items">
    <span>{{ report.resources.os }} / {{ report.resources.arch }}</span>
    <span>{{ report.resources.cpus }} CPUs</span>
    <span>{{ report.resources.free_ram_bytes }} {{ t('bytes available RAM') }}</span>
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
      <span>{{ disk.free_bytes }} {{ t('bytes free') }}</span>
    </li>
    <li
      v-for="status in report.statuses?.filter((s) => !['cleaned', 'rejected'].includes(s.phase))"
      :key="status.id"
      class="items"
    >
      <RouterLink :to="{ path: '/admin/runner', query: { id: status.id } }">{{ status.id }}</RouterLink>
      <span>{{ t(status.phase) }}</span>
      <span v-if="status.reason">{{ t(status.reason) }}</span>
    </li>
  </ul>
</template>
