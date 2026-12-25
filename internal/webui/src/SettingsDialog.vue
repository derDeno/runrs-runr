<script setup lang="ts">
import { onBeforeUnmount, onMounted, useTemplateRef } from 'vue'
import ActionButton from './ActionButton.vue'
import Icon from './Icon.vue'
import { t, useUI } from './store'

defineProps<{
  title: string
  action?: string
  submitLabel?: string
  endpoint?: string
}>()
defineEmits<{ close: [] }>()
const ui = useUI()
const dialog = useTemplateRef('dialog')

onMounted(() => {
  dialog.value!.showModal()
  ui.dialog = dialog.value!
})
onBeforeUnmount(() => {
  ui.dialog = undefined
  dialog.value?.close()
})
</script>
<template>
  <dialog ref="dialog" aria-labelledby="dialog-title" @cancel.prevent="$emit('close')">
    <div class="row">
      <h2 id="dialog-title">{{ title }}</h2>
      <button type="button" class="plain" :aria-label="t('Close')" @click="$emit('close')">
        <Icon name="close" />
      </button>
    </div>
    <form v-if="action" method="post" :action="endpoint ?? '/admin/configuration'">
      <slot />
      <div class="items">
        <ActionButton name="action" :value="action">{{ submitLabel }}</ActionButton>
        <button type="button" class="secondary" @click="$emit('close')">{{ t('Cancel') }}</button>
      </div>
    </form>
    <slot v-else />
  </dialog>
</template>
