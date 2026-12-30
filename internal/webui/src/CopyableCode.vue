<script setup lang="ts">
import Button from 'primevue/button'
import { useTemplateRef } from 'vue'
import { t, useUI } from './store'
import Icon from './Icon.vue'

const { value, label, copied, preformatted } = defineProps<{
  value: string
  label: string
  copied: string
  preformatted?: boolean
}>()
const code = useTemplateRef('code')
const ui = useUI()

async function copy() {
  try {
    await navigator.clipboard.writeText(value)
    ui.notify(copied)
  } catch {
    if (!code.value) return
    window.getSelection()?.selectAllChildren(code.value)
    ui.notify('Copy the selected text manually.', true)
  }
}
</script>
<template>
  <div class="copyable-code">
    <pre v-if="preformatted" ref="code">{{ value }}</pre>
    <code v-else ref="code">{{ value }}</code>
    <Button class="secondary" :aria-label="t(label)" :title="t(label)" @click="copy">
      <Icon name="copy" />
    </Button>
  </div>
</template>
