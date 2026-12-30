<script setup lang="ts">
import Button from 'primevue/button'
import { useUI } from './store'

defineProps<{ disabled?: boolean }>()
const ui = useUI()
</script>
<template>
  <Button type="submit" :disabled="ui.busy || disabled"><slot /></Button>
</template>
