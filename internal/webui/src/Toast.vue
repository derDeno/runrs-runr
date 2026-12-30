<script setup lang="ts">
import { watch, onUnmounted } from 'vue'
import Message from 'primevue/message'
import { useUI, t } from './store'
import Icon from './Icon.vue'

const ui = useUI()
let timer: number
function pause() {
  clearTimeout(timer)
}
function schedule() {
  pause()
  timer = window.setTimeout(() => (ui.notice = undefined), ui.notice?.error ? 12000 : 6000)
}
watch(() => ui.notice, schedule)
onUnmounted(pause)
</script>
<template>
  <Message
    v-if="ui.notice"
    :severity="ui.notice.error ? 'error' : 'success'"
    closable
    :close-button-props="{
      class: 'plain',
      'aria-label': t('Dismiss notification'),
      'aria-keyshortcuts': 'Alt+N',
      title: t('Dismiss notification') + ' (Alt+N)',
      onMousedown: (event: MouseEvent) => event.preventDefault(),
    }"
    :pt="{
      root: {
        id: 'notification',
        role: ui.notice.error ? 'alert' : 'status',
        'aria-live': ui.notice.error ? 'assertive' : 'polite',
      },
      content: 'notification',
      text: 'notification-text',
      transition: { css: false },
    }"
    @close="ui.notice = undefined"
    @pointerenter="pause"
    @pointerleave="schedule"
    @focusin="pause"
    @focusout="schedule"
  >
    <template #icon><Icon :name="ui.notice.error ? 'warning' : 'check'" /></template>
    <template #default>{{ t(ui.notice.message) }}</template>
    <template #closeicon><Icon name="close" /></template>
  </Message>
</template>
