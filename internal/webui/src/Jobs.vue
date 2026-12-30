<script setup lang="ts">
import ExternalLink from './ExternalLink.vue'
import { t } from './store'
import type { Dashboard } from './api'

const { page } = defineProps<{ page: Dashboard }>()
const full = page.Title === 'Job queue'
</script>
<template>
  <div class="table" :class="{ 'settings-table': page.Title === 'Runners' }">
    <table>
      <thead>
        <tr>
          <th>Job</th>
          <th>Repository</th>
          <th>{{ t('Profile') }}</th>
          <th>Status</th>
          <template v-if="full">
            <th>{{ t('Attempt') }}</th>
            <th>{{ t('Runner ID') }}</th>
          </template>
        </tr>
      </thead>
      <tbody>
        <tr v-for="job in page.Jobs" :key="job.URL">
          <td>
            <ExternalLink :href="job.URL">{{ job.Name }}</ExternalLink>
          </td>
          <td>{{ job.Organization }}/{{ job.Repository }}</td>
          <td :data-label="t('Profile')">{{ job.Profile }}</td>
          <td>
            <div class="items">
              <span class="tag" :data-state="job.State">{{ t(job.State) }}</span>
              <span v-if="job.Conclusion">{{ t(job.Conclusion) }}</span>
              <span v-if="job.Host">{{ job.Host }}</span>
            </div>
            <small v-if="job.Waiting.Reason">{{ t(job.Waiting.Reason) }}</small>
            <small v-if="job.Waiting.Hosts?.length" class="items">
              <span>{{ t('Eligible hosts') }}</span>
              <span v-for="host in job.Waiting.Hosts" :key="host">{{ host }}</span>
            </small>
          </td>
          <template v-if="full">
            <td>{{ job.Attempt || '—' }}</td>
            <td>{{ job.RunnerID || '—' }}</td>
          </template>
        </tr>
        <tr v-if="!page.Jobs?.length">
          <td :colspan="full ? 6 : 4">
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
