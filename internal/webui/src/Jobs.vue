<script setup lang="ts">
import Tag from 'primevue/tag'
import ExternalLink from './ExternalLink.vue'
import { t } from './store'
import type { Dashboard } from './api'

const { page } = defineProps<{ page: Dashboard }>()
const full = page.Title === 'Jobs'
const conclusions = new Map([
  ['success', 'Succeeded'],
  ['failure', 'Failed'],
  ['cancelled', 'Cancelled'],
  ['skipped', 'Skipped'],
  ['timed_out', 'Timed out'],
  ['action_required', 'Action required'],
  ['stale', 'Stale'],
  ['neutral', 'Neutral'],
])
</script>
<template>
  <div class="table settings-table jobs-table">
    <table :aria-label="t('Jobs')">
      <thead>
        <tr>
          <th>Job</th>
          <th>Repository</th>
          <th>{{ t('Profile') }}</th>
          <th>Status</th>
          <th>Host</th>
          <template v-if="full">
            <th>{{ t('Attempt') }}</th>
            <th>{{ t('Runner ID') }}</th>
          </template>
        </tr>
      </thead>
      <tbody>
        <tr v-for="job in page.Jobs" :key="job.URL">
          <td class="job-name">
            <ExternalLink :href="job.URL">{{ job.Name }}</ExternalLink>
          </td>
          <td class="job-repo">{{ job.Organization }}/{{ job.Repository }}</td>
          <td :data-label="t('Profile')">{{ job.Profile }}</td>
          <td class="job-status">
            <Tag v-if="job.State === 'Completed' && job.Conclusion" :data-conclusion="job.Conclusion">
              {{ t(conclusions.get(job.Conclusion) ?? job.Conclusion) }}
            </Tag>
            <Tag v-else :data-state="job.State">{{ t(job.State) }}</Tag>
            <small v-if="job.Waiting.Reason">{{ t(job.Waiting.Reason) }}</small>
          </td>
          <td data-label="Host">
            <div>
              <RouterLink
                v-if="page.Managed && job.Host?.startsWith('vm:')"
                :to="'/admin/configuration?section=infrastructure&tab=instances#' + job.Host.slice(3)"
              >
                {{ job.Host }}
              </RouterLink>
              <span v-else>{{ job.Host || '—' }}</span>
              <small v-if="job.Waiting.Hosts?.length" class="items">
                <span>{{ t('Eligible hosts') }}</span>
                <span v-for="host in job.Waiting.Hosts" :key="host">{{ host }}</span>
              </small>
            </div>
          </td>
          <template v-if="full">
            <td :data-label="t('Attempt')">{{ job.Attempt || '—' }}</td>
            <td :data-label="t('Runner ID')">{{ job.RunnerID || '—' }}</td>
          </template>
        </tr>
        <tr v-if="!page.Jobs?.length">
          <td :colspan="full ? 7 : 5">
            {{
              t(
                page.Organization || page.Repository || page.Profile || page.Host || page.Status
                  ? 'No jobs match these filters.'
                  : 'No observed jobs yet.',
              )
            }}
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>
