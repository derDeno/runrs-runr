<script setup lang="ts">
import Button from 'primevue/button'
import Tag from 'primevue/tag'
import ActionButton from './ActionButton.vue'
import AgentUpgradeDialog from './AgentUpgradeDialog.vue'
import CopyableCode from './CopyableCode.vue'
import EditButton from './EditButton.vue'
import ExternalLink from './ExternalLink.vue'
import { t, useUI } from './store'
import type { Config } from './api'
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import HostForm from './HostForm.vue'
import Icon from './Icon.vue'
import SettingsDialog from './SettingsDialog.vue'

const { page } = defineProps<{ page: Config }>()
const ui = useUI()
const router = useRouter()
const editing = ref<string | undefined>(page.HostName || undefined)

function commandLabel(name: string) {
  return t(
    page.AgentActions?.[name] === 'upgrade' ? 'Generate upgrade command' : 'Generate install command',
  )
}

function closeEditor() {
  editing.value = undefined
  if (page.HostName) void router.replace('/admin/configuration?section=hosts')
}
</script>
<template>
  <section id="hosts">
    <div class="row">
      <h2>{{ t('Runner hosts') }}</h2>
      <Button aria-haspopup="dialog" :disabled="ui.busy" @click="editing = ''">
        <Icon name="plus" />
        {{ t('Add host') }}
      </Button>
    </div>
    <p>
      {{
        t(
          'Pause Scheduling or drain the host before upgrading its agent. On Linux, upgrade older agents before applying saved profiles with Update runner profiles.',
        )
      }}
    </p>
    <div class="settings-table">
      <table :aria-label="t('Runner hosts')">
        <thead>
          <tr>
            <th>{{ t('Host name') }}</th>
            <th>{{ t('Platform') }}</th>
            <th>{{ t('Runner profiles') }}</th>
            <th>{{ t('Runner slots') }}</th>
            <th>{{ t('Actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(host, name) in page.Hosts" :key="name">
            <td>
              <strong>{{ name }}</strong>
              <small>{{ t('Self-managed') }}</small>
            </td>
            <td>{{ host.Platform }}</td>
            <td>
              <div class="items">
                <Tag v-for="profile in host.Profiles" :key="profile">
                  {{ profile }} ×
                  {{ Math.min(host.ProfileSlots?.[profile] || 1, host.Parallel || page.Parallel || 1) }}
                </Tag>
              </div>
            </td>
            <td :data-label="t('Runner slots')">
              {{ host.Platform === 'darwin-arm64' ? 1 : host.Parallel || page.Parallel }}
            </td>
            <td>
              <form method="post" action="/admin/configuration" class="inline actions">
                <input type="hidden" name="name" :value="name" />
                <RouterLink
                  v-if="page.AgentActions?.[name] === 'update'"
                  class="button secondary"
                  to="/admin/hosts"
                  :aria-label="t('Update agent in Hosts')"
                  :title="t('Update agent in Hosts')"
                >
                  <Icon name="download" />
                </RouterLink>
                <ActionButton
                  v-else
                  name="action"
                  :value="page.AgentActions?.[name] === 'upgrade' ? 'upgrade agent' : 'installer'"
                  aria-haspopup="dialog"
                  :aria-label="commandLabel(name)"
                  :title="commandLabel(name)"
                >
                  <Icon name="terminal" />
                </ActionButton>
                <ActionButton
                  v-if="page.AgentActions?.[name] && host.Platform !== 'darwin-arm64'"
                  name="action"
                  value="installer"
                  aria-haspopup="dialog"
                  :aria-label="t('Update runner profiles')"
                  :title="t('Update runner profiles')"
                >
                  <Icon name="layers" />
                </ActionButton>
                <ActionButton
                  v-else-if="!page.AgentActions?.[name]"
                  name="action"
                  value="bundle"
                  :aria-label="t('Download enrollment bundle')"
                  :title="t('Download enrollment bundle')"
                >
                  <Icon name="download" />
                </ActionButton>
                <EditButton label="Edit host" :disabled="ui.busy" @click="editing = name" />
              </form>
            </td>
          </tr>
          <tr v-if="!Object.keys(page.Hosts ?? {}).length">
            <td colspan="5">{{ t('No hosts configured.') }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <SettingsDialog
      v-if="editing !== undefined"
      id="edit"
      :title="editing ? t('Edit host') + ' (' + editing + ')' : t('Add host')"
      action="host"
      :submit-label="t('Save host')"
      @close="closeEditor"
    >
      <HostForm :page="page" :name="editing" />
    </SettingsDialog>
    <AgentUpgradeDialog v-if="ui.installer?.AgentUpgrade">
      <RouterLink to="/admin/hosts">{{ t('Hosts') }}</RouterLink>
    </AgentUpgradeDialog>
    <SettingsDialog
      v-else-if="ui.installer"
      id="install-command"
      :title="
        t(ui.installer.ProfileUpdate ? 'Update runner profiles' : 'Install command') +
        ' (' +
        ui.installer.HostName +
        ')'
      "
      @close="ui.installer = undefined"
    >
      <p v-if="ui.installer.ProfileUpdate">
        {{
          t(
            'Update the Linux agent before adding Linux Setup, Linux Docker, General or extra runner slots.',
          )
        }}
        {{
          t(
            'Keep job starts paused. This command pulls the images, replaces the managed agent configuration and restarts the agent. Check the reported profiles under Hosts before resuming starts.',
          )
        }}
      </p>
      <p>
        {{ t('One-time command') }}
        <template v-if="ui.installer.Release">({{ ui.installer.Release }})</template>
      </p>
      <CopyableCode :value="ui.installer.InstallCommand" label="Copy command" copied="Command copied." />
      <p>
        {{ t('Keep this command secret. It expires in 15 minutes and can only download the script once.') }}
      </p>
      <p v-if="page.Hosts?.[ui.installer.HostName]?.Platform === 'darwin-arm64'">
        {{
          t(
            'Initialize Xcode first. /Applications/Xcode.app can belong to root or an administrator. The installer asks for the absolute path to your prepared Apple silicon Flutter SDK.',
          )
        }}
      </p>
      <p>{{ t('Copy the command before closing this dialog.') }}</p>
      <div class="items">
        <Button @click="ui.installer = undefined">{{ t('Close') }}</Button>
        <RouterLink to="/admin/hosts">
          {{ t(ui.installer.ProfileUpdate ? 'Check profiles under Hosts' : 'Open Hosts for approval') }}
        </RouterLink>
      </div>
    </SettingsDialog>
    <details>
      <summary>{{ t('Manual installation with the enrollment bundle') }}</summary>
      <p>
        {{ t('Transfer the bundle to the host, extract it, and run') }}
        <code>sudo sh install.sh AGENT_ARCHIVE</code>
        {{ t('with the matching') }}
        <ExternalLink href="https://github.com/derDeno/runrs-runr/releases">
          {{ t('agent release asset') }}
        </ExternalLink>
        .
        {{
          t(
            'On macOS, pass the matching runner archive and the path to a prepared Apple silicon Flutter SDK as two further arguments. Install and initialize Xcode on the Mac before running the installer.',
          )
        }}
      </p>
    </details>
    <p>
      {{
        t(
          'The enrollment code is valid for 15 minutes. Compare the fingerprint with the agent log and approve it in',
        )
      }}
      <RouterLink to="/admin/hosts">{{ t('Hosts') }}</RouterLink>
      .
    </p>
  </section>
</template>
