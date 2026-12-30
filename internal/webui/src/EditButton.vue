<script setup lang="ts">
import Button from 'primevue/button'
import Icon from './Icon.vue'
import { t } from './store'

const { label = 'Edit' } = defineProps<{ label?: string }>()
</script>
<template>
  <Button class="secondary" aria-haspopup="dialog" :aria-label="t(label)" :title="t(label)">
    <Icon name="edit" />
  </Button>
</template>
