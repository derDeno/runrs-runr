<script setup lang="ts">
import { t } from './store'
import type { Page, Assignment } from './api'

const { page } = defineProps<{ page: Page & { Items: Assignment[] } }>()
const first = page.Items[0]
</script>
<template>
  <p class="items">
    <code>{{ first.ID }}</code>
    <span>{{ first.Organization }}</span>
    <span>{{ first.Host }}</span>
    <span>{{ first.Profile }}</span>
  </p>
  <div class="table settings-table">
    <table :aria-label="t(page.Title)">
      <thead>
        <tr>
          <th>{{ t('Time') }}</th>
          <th>{{ t('Phase') }}</th>
          <th>{{ t('Reason') }}</th>
          <th>{{ t('Runner ID') }}</th>
          <th>{{ t('Job ID') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(item, i) in page.Items" :key="i">
          <td>{{ item.Updated }}</td>
          <td :data-label="t('Phase')">{{ t(item.Phase) }}</td>
          <td :data-label="t('Reason')">{{ t(item.Reason) }}</td>
          <td :data-label="t('Runner ID')">{{ item.RunnerID || '—' }}</td>
          <td :data-label="t('Job ID')">{{ item.JobID || '—' }}</td>
        </tr>
      </tbody>
    </table>
  </div>
</template>
