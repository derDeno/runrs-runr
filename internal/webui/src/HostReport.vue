<script setup lang="ts">
import { computed } from 'vue'
import { t, useUI } from './store'
import type { Report } from './api'
import OnlineBadge from './OnlineBadge.vue'

const { report } = defineProps<{
  report: Report
  runnerReportFresh: boolean
  lastSeen?: string
  offlineSince?: string
}>()
const resources = computed(() => report.resources)
const runners = computed(() => report.inventory?.runners ?? {})
const profiles = computed(() =>
  [...new Set([...(resources.value.profiles ?? []), ...Object.keys(runners.value)])].sort(),
)
const images = computed(() => profiles.value.filter((name) => runners.value[name]?.image))
const statuses = computed(() => report.statuses?.filter((s) => !['cleaned', 'rejected'].includes(s.phase)))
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
  <div class="host-report">
    <p>{{ t('Self-managed host with a persistent agent. VM pools cannot delete this machine.') }}</p>
    <p v-if="resources.os === 'darwin'">
      {{ t('One native runner at a time. Each job has a private home and keychain path.') }}
    </p>
    <p v-if="resources.os === 'darwin' && resources.installations?.length" class="items">
      <span>{{ t('Reported GitHub installation IDs') }}</span>
      <code v-for="id in resources.installations" :key="id">{{ id }}</code>
    </p>
    <dl class="items host-resources">
      <div>
        <dt>{{ t('Platform') }}</dt>
        <dd>{{ resources.os }} / {{ resources.arch }}</dd>
      </div>
      <div>
        <dt>{{ t('CPU cores') }}</dt>
        <dd>{{ resources.cpus }}</dd>
      </div>
      <div v-if="resources.free_ram_bytes != null">
        <dt>{{ t('Available RAM') }}</dt>
        <dd :title="resources.free_ram_bytes.toLocaleString(ui.lang) + ' B'">
          {{ formatBytes(resources.free_ram_bytes) }}
        </dd>
      </div>
      <div>
        <dt>{{ t('Runner slots') }}</dt>
        <dd>{{ resources.parallel ?? '—' }}</dd>
      </div>
    </dl>
    <div v-if="report.inventory" class="items host-version">
      <span>{{ t('Agent build') }}</span>
      <code>{{ report.inventory.agent?.version || t('unknown') }}</code>
    </div>
    <p v-else>{{ t('Agent and runner versions are unavailable.') }}</p>

    <template v-if="statuses?.length">
      <h3>{{ t('Runner status') }}</h3>
      <ul>
        <li v-for="status in statuses" :key="status.id" class="items">
          <strong v-if="status.profile">{{ status.profile }}</strong>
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

    <table v-if="profiles.length" :aria-label="t('Runner profiles')">
      <thead>
        <tr>
          <th>{{ t('Profile') }}</th>
          <th v-if="images.length">{{ t('Image build') }}</th>
          <th>{{ t('GitHub runner') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="profile in profiles" :key="profile">
          <th scope="row">{{ profile }} × {{ resources.profile_slots?.[profile] || 1 }}</th>
          <td v-if="images.length" :data-label="t('Image build')">
            <span v-if="runners[profile]?.image && !runners[profile].image_id" class="missing-image">
              {{ t('Local image unavailable') }}
            </span>
            <code v-else>{{ runners[profile]?.image_build?.version || t('unknown') }}</code>
          </td>
          <td :data-label="t('GitHub runner')">
            <code>{{ runners[profile]?.github_runner || t('unknown') }}</code>
          </td>
        </tr>
      </tbody>
    </table>

    <template v-if="resources.toolchain_error || resources.toolchains">
      <h3>{{ t('Developer tools') }}</h3>
      <p v-if="resources.toolchain_error">{{ t(resources.toolchain_error) }}</p>
      <ul v-if="resources.toolchains">
        <li v-for="(version, tool) in resources.toolchains" :key="tool" class="items host-pair">
          <span>{{ tool }}</span>
          <span>{{ version }}</span>
        </li>
      </ul>
    </template>
    <template v-if="resources.disks?.length">
      <h3>{{ t('Disk') }}</h3>
      <ul>
        <li v-for="disk in resources.disks" :key="disk.path" class="items host-pair">
          <code>{{ disk.path }}</code>
          <span :title="disk.free_bytes.toLocaleString(ui.lang) + ' B'">
            {{ formatBytes(disk.free_bytes) }} {{ t('free') }}
          </span>
        </li>
      </ul>
    </template>

    <details v-if="report.inventory?.agent?.revision || images.length">
      <summary>{{ t('Technical details') }}</summary>
      <dl v-if="report.inventory?.agent?.revision">
        <dt>{{ t('Agent commit') }}</dt>
        <dd>
          <code>{{ report.inventory.agent.revision }}</code>
        </dd>
      </dl>
      <div v-for="profile in images" :key="profile">
        <h3>{{ profile }}</h3>
        <dl>
          <dt>Image</dt>
          <dd>
            <code>{{ runners[profile].image }}</code>
          </dd>
          <template v-if="runners[profile].image_id">
            <dt>{{ t('Image ID') }}</dt>
            <dd>
              <code>{{ runners[profile].image_id }}</code>
            </dd>
          </template>
          <template v-if="runners[profile].image_build?.revision">
            <dt>{{ t('Image commit') }}</dt>
            <dd>
              <code>{{ runners[profile].image_build.revision }}</code>
            </dd>
          </template>
        </dl>
      </div>
    </details>
  </div>
</template>
