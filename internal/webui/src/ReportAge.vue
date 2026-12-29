<script setup lang="ts">
import { computed } from 'vue'
import { t, useUI } from './store'

const { at } = defineProps<{ at: string }>()
const ui = useUI()
const relative = computed(() => new Intl.RelativeTimeFormat(ui.lang, { style: 'short' }))
const age = computed(() => {
  const seconds = Math.floor((ui.now - Date.parse(at)) / 1000)
  if (seconds <= 0) return t('just now')
  if (seconds < 60) return relative.value.format(-seconds, 'second')
  if (seconds < 3600) return relative.value.format(-Math.floor(seconds / 60), 'minute')
  if (seconds < 86400) return relative.value.format(-Math.floor(seconds / 3600), 'hour')
  return relative.value.format(-Math.floor(seconds / 86400), 'day')
})
</script>
<template>
  <time :datetime="at" :title="at.replace('T', ' ').replace('Z', ' UTC')">{{ age }}</time>
</template>
