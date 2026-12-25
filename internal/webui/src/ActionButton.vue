<script setup lang="ts">
import Button from 'primevue/button'
import { useUI } from './store'

const ui = useUI()
</script>
<template>
  <Button type="submit" :disabled="ui.busy"><slot /></Button>
</template>
