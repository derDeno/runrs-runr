<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import ActionButton from './ActionButton.vue'
import CopyableCode from './CopyableCode.vue'
import { useUI, t } from './store'
import type { Admin } from './api'
import Icon from './Icon.vue'
import HostReport from './HostReport.vue'
import SettingsDialog from './SettingsDialog.vue'

const { page } = defineProps<{ page: Admin }>()
const ui = useUI()
const inviting = ref(false)
const selectedName = ref('')
// Live updates replace the host objects, including the report in the open dialog.
const selected = computed(() => page.Hosts?.find((host) => host.name === selectedName.value))
watch(selected, (host) => {
  if (!host?.report && host?.enrollment !== 'pending approval') selectedName.value = ''
})

function closeInvitation() {
  inviting.value = false
  ui.invitation = undefined
}
</script>
<template>
  <section>
    <div class="row">
      <h2>{{ t('Runner hosts') }}</h2>
      <div class="items">
        <RouterLink v-if="page.Managed" class="button secondary" to="/admin/configuration?section=hosts">
          {{ t('Configure a host') }}
          <Icon name="arrow" />
        </RouterLink>
        <button v-if="page.HasHosts" type="button" aria-haspopup="dialog" @click="inviting = true">
          <Icon name="plus" />
          {{ t('Create invitation') }}
        </button>
      </div>
    </div>
    <p v-if="!page.HasHosts">{{ t('The host listener is disabled.') }}</p>
    <div v-else class="settings-table">
      <table :aria-label="t('Runner hosts')">
        <thead>
          <tr>
            <th>{{ t('Host name') }}</th>
            <th>Status</th>
            <th>{{ t('Last contact') }}</th>
            <th>{{ t('Actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="host in page.Hosts" :key="host.name">
            <td>
              <strong>{{ host.name }}</strong>
              <small v-if="host.report">
                {{ host.report.resources.os }} / {{ host.report.resources.arch }}
              </small>
            </td>
            <td>
              <span class="tag">{{ t(host.enrollment) }}</span>
              <small v-if="host.Draining">{{ t('Draining') }}</small>
              <small v-if="host.last_seen && !host.Fresh">{{ t('Offline or stale') }}</small>
            </td>
            <td :data-label="t('Last contact')">
              <time v-if="host.last_seen" :datetime="host.last_seen">
                {{ host.last_seen.replace('T', ' ').replace('Z', ' UTC') }}
              </time>
              <span v-else>{{ t('Never') }}</span>
            </td>
            <td>
              <form class="inline actions" method="post" action="/admin">
                <input type="hidden" name="target" :value="host.name" />
                <button
                  v-if="host.enrollment === 'pending approval'"
                  type="button"
                  aria-haspopup="dialog"
                  :aria-label="t('Approve host')"
                  :title="t('Approve host')"
                  @click="selectedName = host.name"
                >
                  <Icon name="check" />
                </button>
                <button
                  v-else-if="host.report"
                  type="button"
                  aria-haspopup="dialog"
                  :aria-label="t('Details')"
                  :title="t('Details')"
                  @click="selectedName = host.name"
                >
                  <Icon name="eye" />
                </button>
                <ActionButton
                  v-if="host.enrollment === 'enrolled'"
                  name="action"
                  :value="host.Draining ? 'accept jobs' : 'drain'"
                  :aria-label="t(host.Draining ? 'Accept new jobs' : 'Drain host')"
                  :title="t(host.Draining ? 'Accept new jobs' : 'Drain host')"
                >
                  <Icon :name="host.Draining ? 'play' : 'pause'" />
                </ActionButton>
                <ActionButton
                  v-if="
                    host.enrollment !== 'revoked' &&
                    (host.Draining || ['invited', 'pending approval'].includes(host.enrollment))
                  "
                  name="action"
                  value="revoke"
                  :aria-label="t('Revoke host access')"
                  :title="t('Revoke host access')"
                  :data-confirm="t('Revoke access for this host?')"
                >
                  <Icon name="trash" />
                </ActionButton>
              </form>
            </td>
          </tr>
          <tr v-if="!page.Hosts?.length">
            <td colspan="4">{{ t('No hosts registered.') }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <SettingsDialog
      v-if="ui.invitation"
      :title="t('Enrollment code') + ' (' + ui.invitation.host + ')'"
      @close="closeInvitation"
    >
      <p>{{ t('Copy the enrollment code before closing this dialog.') }}</p>
      <CopyableCode
        :value="ui.invitation.Invitation"
        label="Copy enrollment code"
        copied="Enrollment code copied."
      />
      <p>{{ t('Invitation expires in 15 minutes. Transfer the code securely to the host.') }}</p>
      <p>{{ t('Save the code in the enrollment file on the Linux host and run') }}</p>
      <CopyableCode :value="ui.invitation.Command" label="Copy command" copied="Command copied." />
      <button type="button" @click="closeInvitation">{{ t('Close') }}</button>
    </SettingsDialog>
    <SettingsDialog
      v-else-if="inviting && page.HasHosts"
      :title="t('Create invitation')"
      action="invite"
      endpoint="/admin"
      :submit-label="t('Create invitation')"
      @close="closeInvitation"
    >
      <label>
        {{ t('Host name') }}
        <input name="target" pattern="[a-z0-9][a-z0-9\-]{0,47}" required autofocus />
      </label>
    </SettingsDialog>
    <SettingsDialog
      v-else-if="selected?.enrollment === 'pending approval'"
      :key="selected.key_sha256"
      :title="t('Approve host') + ' (' + selected.name + ')'"
      action="approve"
      endpoint="/admin"
      :submit-label="t('Approve host')"
      @close="selectedName = ''"
    >
      <input type="hidden" name="target" :value="selected.name" />
      <p>
        {{ t('Reported fingerprint') }}
        <code>{{ selected.key_sha256 }}</code>
      </p>
      <label>
        {{ t('Fingerprint from the host') }}
        <input name="fingerprint" required autofocus />
      </label>
    </SettingsDialog>
    <SettingsDialog
      v-else-if="selected?.report"
      :title="t('Details') + ' (' + selected.name + ')'"
      @close="selectedName = ''"
    >
      <HostReport :report="selected.report" />
    </SettingsDialog>
  </section>
</template>
