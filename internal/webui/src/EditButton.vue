<script setup lang="ts">
import Icon from './Icon.vue'
import { t } from './store'

const { label = 'Edit' } = defineProps<{ label?: string }>()
</script>
<template>
  <button type="button" class="secondary" aria-haspopup="dialog" :aria-label="t(label)" :title="t(label)">
    <Icon name="edit" />
  </button>
</template>
