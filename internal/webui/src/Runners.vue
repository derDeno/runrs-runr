<script setup lang="ts">
import Tag from 'primevue/tag'
import { computed } from 'vue'
import type { Dashboard } from './api'
import { t } from './store'
import ExternalLink from './ExternalLink.vue'
import OnlineBadge from './OnlineBadge.vue'
import Jobs from './Jobs.vue'

const { page } = defineProps<{ page: Dashboard }>()
const runners = computed(() => page.Assignments ?? [])
const online = computed(() => runners.value.filter((runner) => runner.RunnerOnline).length)
</script>
<template>
  <div class="row">
    <h2>{{ t('Runner status') }}</h2>
    <div class="items">
      <Tag data-online="true">{{ t('Online') }} ({{ online }})</Tag>
      <Tag data-online="false">{{ t('Offline') }} ({{ runners.length - online }})</Tag>
      <RouterLink to="/assignments">{{ t('Assignments') }}</RouterLink>
    </div>
  </div>
  <div class="table settings-table">
    <table :aria-label="t('Runners')">
      <thead>
        <tr>
          <th>{{ t('Runner ID') }}</th>
          <th>Host / {{ t('Profile') }}</th>
          <th>{{ t('Connection') }}</th>
          <th>{{ t('Phase') }}</th>
          <th>{{ t('Current job') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="runner in runners" :key="runner.Host + '/' + runner.ID">
          <td>
            <code v-if="runner.ReportOnly">{{ runner.ID }}</code>
            <RouterLink v-else :to="{ path: '/admin/runner', query: { id: runner.ID } }">
              {{ runner.RunnerID || runner.ID }}
            </RouterLink>
            <small>{{ runner.Organization }}</small>
          </td>
          <td>{{ runner.Host }} / {{ runner.Profile }}</td>
          <td :data-label="t('Connection')">
            <OnlineBadge
              :online="runner.RunnerOnline"
              :last-seen="runner.RunnerLastSeen"
              :offline-since="runner.RunnerOfflineSince"
            />
          </td>
          <td :data-label="t('Phase')">
            <span>
              <template v-if="runner.RunnerPhase === 'running' && !runner.RunnerOnline">
                {{ t('Last reported phase') }} ({{ t(runner.RunnerPhase) }})
              </template>
              <template v-else>{{ t(runner.RunnerPhase || runner.Phase) }}</template>
              <small v-if="runner.Reason && !runner.RunnerOnline">{{ t(runner.Reason) }}</small>
            </span>
          </td>
          <td :data-label="t('Current job')">
            <div v-if="runner.CurrentJob">
              <small v-if="!runner.RunnerOnline">{{ t('Last known job') }}</small>
              <ExternalLink :href="runner.CurrentJob.URL">{{ runner.CurrentJob.Name }}</ExternalLink>
              <small>{{ runner.CurrentJob.Organization }}/{{ runner.CurrentJob.Repository }}</small>
            </div>
            <span v-else>—</span>
          </td>
        </tr>
        <tr v-if="!runners.length">
          <td colspan="5">{{ t('No runners match this view. Runners start on demand.') }}</td>
        </tr>
      </tbody>
    </table>
  </div>
  <div class="row">
    <h2>{{ t('Job queue') }} ({{ page.Queued }})</h2>
    <RouterLink to="/jobs?status=Queued">{{ t('All queued jobs') }}</RouterLink>
  </div>
  <p>{{ t('GitHub assigns each waiting job to a runner when it starts.') }}</p>
  <Jobs v-if="page.Jobs?.length" :page="page" />
  <p v-else>{{ t('No waiting jobs.') }}</p>
</template>
