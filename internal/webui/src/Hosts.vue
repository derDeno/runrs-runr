<script setup lang="ts">
import Button from 'primevue/button'
import InputText from 'primevue/inputtext'
import Tag from 'primevue/tag'
import { computed, ref, watch } from 'vue'
import ActionButton from './ActionButton.vue'
import CopyableCode from './CopyableCode.vue'
import { useUI, t } from './store'
import type { Admin } from './api'
import Icon from './Icon.vue'
import HostReportDialog from './HostReportDialog.vue'
import OnlineBadge from './OnlineBadge.vue'
import ReportAge from './ReportAge.vue'
import SettingsDialog from './SettingsDialog.vue'

const { page } = defineProps<{ page: Admin }>()
const ui = useUI()
// An empty name starts a new invitation. A host name renews an expired one.
const inviting = ref<string>()
const selectedName = ref('')
// Live updates replace the host objects, including the report in the open dialog.
const selected = computed(() => page.Hosts?.find((host) => host.name === selectedName.value))
const awaitingApproval = computed(() =>
  page.Hosts?.some((host) => host.name === ui.invitation?.host && host.enrollment === 'pending approval'),
)
watch(selected, (host) => {
  if (!host?.report && host?.enrollment !== 'pending approval') selectedName.value = ''
})

function closeInvitation() {
  inviting.value = undefined
  ui.invitation = undefined
}

function openApproval(name: string) {
  selectedName.value = name
  closeInvitation()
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
        <Button v-if="page.HasHosts" aria-haspopup="dialog" @click="inviting = ''">
          <Icon name="plus" />
          {{ t('Create invitation') }}
        </Button>
      </div>
    </div>
    <p v-if="!page.HasHosts">{{ t('The host listener is disabled.') }}</p>
    <div v-else class="settings-table">
      <table :aria-label="t('Runner hosts')">
        <thead>
          <tr>
            <th>{{ t('Host name') }}</th>
            <th>Status</th>
            <th>{{ t('Connection') }}</th>
            <th>{{ t('Runner profiles') }}</th>
            <th>{{ t('Runner slots') }}</th>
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
              <small v-if="host.report">
                {{ t('Agent build') }}
                <code>{{ host.report.inventory?.agent?.version || t('unknown') }}</code>
              </small>
            </td>
            <td>
              <Tag>{{ t(host.enrollment) }}</Tag>
              <small v-if="host.enrollment === 'invited'">
                {{ t('Waiting for the agent’s fingerprint. If this persists, check the agent log.') }}
              </small>
              <small v-else-if="host.enrollment === 'pending approval'">
                {{ t('Click the check mark to verify the fingerprint.') }}
              </small>
              <small v-else-if="host.enrollment === 'expired'">
                {{ t('A new invitation is required for approval.') }}
              </small>
              <small v-if="host.enrollment_expires">
                {{ t('Valid until') }}
                <time :datetime="host.enrollment_expires">
                  {{ new Date(host.enrollment_expires).toLocaleTimeString(ui.lang) }}
                </time>
              </small>
              <small v-if="host.Draining">{{ t('Draining') }}</small>
              <small v-if="host.AgentUpdate">{{ t(host.AgentUpdate) }}</small>
              <small v-else-if="host.CanUpgradeAgent">
                {{
                  t(
                    host.Draining
                      ? 'Run the one-time upgrade command to enable remote updates.'
                      : 'Drain the host to generate an upgrade command.',
                  )
                }}
              </small>
              <small v-else-if="host.Draining && host.Fresh && !host.report?.inventory?.update">
                {{ t('Remote agent updates unavailable') }}
              </small>
            </td>
            <td :data-label="t('Connection')">
              <OnlineBadge
                v-if="host.enrollment === 'enrolled' && (host.last_seen || host.report)"
                :online="host.Fresh"
                :offline-since="host.OfflineSince"
              />
              <span v-else-if="host.enrollment === 'enrolled'">{{ t('Awaiting first report') }}</span>
              <span v-else>—</span>
            </td>
            <td :data-label="t('Runner profiles')">
              <div v-if="host.report?.resources.profiles?.length" class="items">
                <span v-for="profile in host.report.resources.profiles" :key="profile">
                  {{ profile }} × {{ host.report.resources.profile_slots?.[profile] || 1 }}
                </span>
              </div>
              <span v-else>—</span>
            </td>
            <td :data-label="t('Runner slots')">
              <RouterLink
                v-if="host.report"
                :to="{ path: '/runners', query: { host: host.name } }"
                :title="t('Runners')"
              >
                {{ host.report.resources.parallel || 1 }}
              </RouterLink>
              <span v-else>—</span>
            </td>
            <td :data-label="t('Last contact')">
              <span v-if="host.last_seen">
                <ReportAge :at="host.last_seen" />
                <small>{{ host.last_seen.replace('T', ' ').replace('Z', ' UTC') }}</small>
              </span>
              <span v-else>{{ t('Never') }}</span>
            </td>
            <td>
              <form class="inline actions" method="post" action="/admin">
                <input type="hidden" name="target" :value="host.name" />
                <Button
                  v-if="host.enrollment === 'expired'"
                  aria-haspopup="dialog"
                  @click="inviting = host.name"
                >
                  {{ t('Invite again') }}
                </Button>
                <Button
                  v-else-if="host.enrollment === 'pending approval'"
                  aria-haspopup="dialog"
                  :aria-label="t('Approve host')"
                  :title="t('Approve host')"
                  @click="selectedName = host.name"
                >
                  <Icon name="check" />
                </Button>
                <Button
                  v-else-if="host.report"
                  aria-haspopup="dialog"
                  :aria-label="t('Details')"
                  :title="t('Details')"
                  @click="selectedName = host.name"
                >
                  <Icon name="eye" />
                </Button>
                <ActionButton
                  v-if="host.enrollment === 'enrolled' && host.AgentUpdate !== 'Updating agent'"
                  name="action"
                  :value="host.Draining ? 'accept jobs' : 'drain'"
                  :aria-label="t(host.Draining ? 'Accept new jobs' : 'Drain host')"
                  :title="t(host.Draining ? 'Accept new jobs' : 'Drain host')"
                >
                  <Icon :name="host.Draining ? 'play' : 'pause'" />
                </ActionButton>
                <ActionButton
                  v-if="
                    host.enrollment === 'enrolled' &&
                    host.Fresh &&
                    host.report?.inventory?.update &&
                    host.AgentUpdate !== 'Updating agent'
                  "
                  name="action"
                  value="update agent"
                  :disabled="!host.Draining"
                  :aria-label="t('Update agent')"
                  :title="t(host.Draining ? 'Update agent' : 'Drain the host before updating the agent.')"
                  :data-confirm="
                    t('Install the agent from this controller release and restart it?') +
                    ` (${host.name}, ${page.ControllerBuild.version})`
                  "
                >
                  <Icon name="download" />
                </ActionButton>
                <ActionButton
                  v-else-if="host.CanUpgradeAgent"
                  name="action"
                  value="upgrade agent"
                  :disabled="!host.Draining"
                  aria-haspopup="dialog"
                  :aria-label="t('Generate upgrade command')"
                  :title="
                    t(
                      host.Draining
                        ? 'Generate upgrade command'
                        : 'Drain the host before updating the agent.',
                    )
                  "
                >
                  <Icon name="terminal" />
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
            <td colspan="7">{{ t('No hosts registered.') }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <SettingsDialog
      v-if="ui.installer"
      :title="t('Upgrade agent') + ' (' + ui.installer.HostName + ')'"
      @close="ui.installer = undefined"
    >
      <p>
        {{
          t(
            'Run this command on the drained host. It installs the agent, enables remote updates and restarts the service. Enrollment and runner settings stay in place.',
          )
        }}
      </p>
      <p>{{ t('One-time command') }} ({{ ui.installer.Release }})</p>
      <CopyableCode :value="ui.installer.InstallCommand" label="Copy command" copied="Command copied." />
      <p>
        {{ t('Keep this command secret. It expires in 15 minutes and can only download the script once.') }}
      </p>
      <p>{{ t('Wait for a fresh report and the Update agent action before accepting new jobs.') }}</p>
      <Button @click="ui.installer = undefined">{{ t('Close') }}</Button>
    </SettingsDialog>
    <SettingsDialog
      v-else-if="ui.invitation"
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
      <template v-if="inviting === ui.invitation.host">
        <p>
          {{
            t(
              'Replace the old code in the agent’s enrollment file, keeping its permissions. Restart the installed service.',
            )
          }}
        </p>
        <strong>Linux</strong>
        <p><code>/etc/runrs-runr/enrollment.code</code></p>
        <CopyableCode
          value="sudo systemctl restart runrs-runr-agent.service"
          label="Copy command"
          copied="Command copied."
        />
        <strong>macOS</strong>
        <p><code>/private/etc/runrs-runr/enrollment.code</code></p>
        <CopyableCode
          value="sudo launchctl kickstart -k system/com.runrs-runr.agent"
          label="Copy command"
          copied="Command copied."
        />
      </template>
      <template v-else>
        <p>{{ t('Save the code in the enrollment file on the Linux host and run') }}</p>
        <CopyableCode :value="ui.invitation.Command" label="Copy command" copied="Command copied." />
      </template>
      <p v-if="!awaitingApproval">
        {{ t('Once the agent reports its fingerprint, click the check mark in Hosts to approve it.') }}
      </p>
      <div class="items">
        <Button
          v-if="awaitingApproval"
          aria-haspopup="dialog"
          :aria-label="t('Approve host')"
          :title="t('Approve host')"
          @click="openApproval(ui.invitation.host)"
        >
          <Icon name="check" />
        </Button>
        <Button :class="{ secondary: awaitingApproval }" @click="closeInvitation">
          {{ t('Close') }}
        </Button>
      </div>
    </SettingsDialog>
    <SettingsDialog
      v-else-if="inviting !== undefined && page.HasHosts"
      :title="t(inviting ? 'Invite again' : 'Create invitation')"
      action="invite"
      endpoint="/admin"
      :submit-label="t('Create invitation')"
      @close="closeInvitation"
    >
      <p v-if="inviting">
        {{
          t(
            'The previous invitation expired. Use the new code on the installed host and approve it within 15 minutes.',
          )
        }}
      </p>
      <label>
        {{ t('Host name') }}
        <InputText
          name="target"
          :model-value="inviting || undefined"
          :readonly="!!inviting"
          pattern="[a-z0-9][a-z0-9\-]{0,47}"
          required
          autofocus
        />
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
      <p>
        {{
          t(
            'Compare this fingerprint with key_sha256 in the agent log. Enter the value from the log only if they match.',
          )
        }}
      </p>
      <label>
        {{ t('Fingerprint from the host') }}
        <InputText name="fingerprint" required autofocus />
      </label>
    </SettingsDialog>
    <HostReportDialog v-else-if="selected?.report" :host="selected" @close="selectedName = ''" />
  </section>
</template>
