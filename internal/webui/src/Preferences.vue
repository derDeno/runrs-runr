<script setup lang="ts">
import { useUI, t } from './store'
import Icon from './Icon.vue'

defineProps<{ expanded?: boolean }>()
const ui = useUI()
function change(e: Event) {
  const input = e.target as HTMLSelectElement
  ui.preference(input.dataset.pref!, input.value)
}
</script>
<template>
  <div :class="expanded ? 'grid' : 'prefs'">
    <label>
      <template v-if="expanded">{{ t('Language') }}</template>
      <Icon v-else name="globe" />
      <select data-pref="lang" :aria-label="t('Language')" :value="ui.lang" @change="change">
        <option value="en">English</option>
        <option value="de">Deutsch</option>
      </select>
    </label>
    <label>
      <template v-if="expanded">{{ t('Color scheme') }}</template>
      <Icon v-else name="sun" />
      <select data-pref="theme" :aria-label="t('Color scheme')" :value="ui.theme" @change="change">
        <option value="auto">{{ t('System') }}</option>
        <option value="light">{{ t('Light') }}</option>
        <option value="dark">{{ t('Dark') }}</option>
      </select>
    </label>
  </div>
</template>
