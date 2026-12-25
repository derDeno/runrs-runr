<script setup lang="ts">
import { watch, onUnmounted } from 'vue'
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
  <div
    v-if="ui.notice"
    id="notification"
    class="notification"
    :data-status="ui.notice.error ? 'error' : 'success'"
    @pointerenter="pause"
    @pointerleave="schedule"
    @focusin="pause"
    @focusout="schedule"
  >
    <span><Icon :name="ui.notice.error ? 'warning' : 'check'" /></span>
    <span data-message :role="ui.notice.error ? 'alert' : 'status'">{{ t(ui.notice.message) }}</span>
    <button
      type="button"
      class="plain"
      :aria-label="t('Dismiss notification')"
      @click="ui.notice = undefined"
    >
      <Icon name="close" />
    </button>
  </div>
</template>
