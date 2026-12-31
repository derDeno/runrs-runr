<script setup lang="ts">
import { ref, useId } from 'vue'
import Button from 'primevue/button'
import Dialog from 'primevue/dialog'
import ActionButton from './ActionButton.vue'
import Icon from './Icon.vue'
import { t, useUI } from './store'

defineProps<{
  title: string
  action?: string
  submitLabel?: string
  endpoint?: string
  confirmation?: boolean
}>()
defineEmits<{ close: [] }>()
const visible = ref(true)
const ui = useUI()
const titleId = useId()
function close() {
  visible.value = false
}
</script>
<template>
  <!-- Keep form submissions bubbling to the controller in App.vue. -->
  <Dialog
    v-model:visible="visible"
    modal
    append-to="self"
    :auto-z-index="false"
    :draggable="false"
    :close-on-escape="confirmation || !ui.confirmation"
    :aria-labelledby="titleId"
    :close-button-props="{ class: 'plain', 'aria-label': t('Close') }"
    :pt="{ mask: 'dialog-mask', header: 'row', content: 'dialog-content', transition: { css: false } }"
    @hide="$emit('close')"
  >
    <template #header>
      <h2 :id="titleId">{{ title }}</h2>
    </template>
    <template #closeicon><Icon name="close" /></template>
    <form v-if="action" method="post" :action="endpoint ?? '/admin/configuration'">
      <slot />
      <div class="items">
        <ActionButton name="action" :value="action">{{ submitLabel }}</ActionButton>
        <Button class="secondary" @click="close">{{ t('Cancel') }}</Button>
      </div>
    </form>
    <slot v-else :close="close" />
  </Dialog>
</template>
