<script setup lang="ts">
import Icon from './Icon.vue'
import { t } from './store'

defineProps<{ href: string }>()
</script>

<template>
  <a :href="href" target="_blank" rel="noopener noreferrer" :title="t('Opens in a new tab')">
    <slot /><Icon name="external-link" />
  </a>
</template>
