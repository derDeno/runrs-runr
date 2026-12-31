<script setup lang="ts">
import Button from 'primevue/button'
import CopyableCode from './CopyableCode.vue'
import SettingsDialog from './SettingsDialog.vue'
import { t, useUI } from './store'

const ui = useUI()
</script>
<template>
  <SettingsDialog
    v-if="ui.installer"
    :title="t('Upgrade agent') + ' (' + ui.installer.HostName + ')'"
    @close="ui.installer = undefined"
  >
    <p>
      {{
        t(
          'Keep new jobs paused while you run this command on the host. It installs the agent, enables remote updates and restarts the service. Enrollment and runner settings stay in place.',
        )
      }}
    </p>
    <p>{{ t('One-time command') }} ({{ ui.installer.Release }})</p>
    <CopyableCode :value="ui.installer.InstallCommand" label="Copy command" copied="Command copied." />
    <p>
      {{ t('Keep this command secret. It expires in 15 minutes and can only download the script once.') }}
    </p>
    <p>{{ t('Wait for a fresh report and the Update agent action before accepting new jobs.') }}</p>
    <div class="items">
      <Button @click="ui.installer = undefined">{{ t('Close') }}</Button>
      <slot />
    </div>
  </SettingsDialog>
</template>
