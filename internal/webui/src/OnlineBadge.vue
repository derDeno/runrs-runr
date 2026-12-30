<script setup lang="ts">
import Tag from 'primevue/tag'
import { t, useUI } from './store'
import ReportAge from './ReportAge.vue'

defineProps<{ online: boolean; offlineSince?: string; lastSeen?: string }>()
const ui = useUI()
</script>
<template>
  <span>
    <Tag :data-online="online">{{ t(online ? 'Online' : 'Offline') }}</Tag>
    <small v-if="!online && offlineSince">
      {{ t('Since') }}
      <time :datetime="offlineSince" :title="offlineSince">
        {{ new Date(offlineSince).toLocaleString(ui.lang, { dateStyle: 'short', timeStyle: 'medium' }) }}
      </time>
    </small>
    <small v-if="lastSeen">
      {{ t('Last report') }}
      <ReportAge :at="lastSeen" />
    </small>
  </span>
</template>
