<script setup lang="ts">
import ActionButton from './ActionButton.vue'
import EditButton from './EditButton.vue'
import { t } from './store'
import { shallowRef } from 'vue'
import SettingsDialog from './SettingsDialog.vue'
import { build, type Admin, type Limit } from './api'
import Preferences from './Preferences.vue'
import Icon from './Icon.vue'
import Connections from './Connections.vue'

defineProps<{ page: Admin }>()
defineEmits<{ refresh: [] }>()
const editing = shallowRef<Limit>()
function limitTarget(item: Limit) {
  return item.Name + (item.Profile ? ' (' + item.Profile + ')' : '')
}
const fields = [
  ['parallel', 'parallel', 'Parallel slots'],
  ['cpu', 'reserve_cpu', 'CPU reserve'],
  ['ram', 'reserve_ram', 'RAM reserve (bytes)'],
  ['disk', 'reserve_disk', 'Disk reserve (bytes)'],
  ['cache_bytes', 'cache_bytes', 'Cache budget (bytes)'],
  ['cache_hours', 'cache_hours', 'Cache age (hours)'],
] as const
</script>
<template>
  <template v-if="page.Title === 'Settings'">
    <div class="tiles">
      <RouterLink v-for="link in page.Links" :to="link.URL" :key="link.URL">
        <Icon :name="link.Icon" />
        <div>
          <strong>{{ t(link.Title) }}</strong>
          <small>{{ t(link.Description) }}</small>
        </div>
      </RouterLink>
    </div>
    <section>
      <h2>Controller</h2>
      <p>
        {{ t('Controller build') }}
        <code>{{ build(page.ControllerBuild) }}</code>
      </p>
      <p>
        {{
          t(
            page.Managed
              ? 'Managed through this interface'
              : 'Network, apps and runner profiles are configured in files.',
          )
        }}
      </p>
      <RouterLink v-if="page.Connections?.length" to="/admin/github" class="items">
        <span class="tag" v-for="item in page.Connections" :key="item.id">{{ item.organization }}</span>
      </RouterLink>
      <h3>{{ t('Offline timeouts') }}</h3>
      <p>
        {{
          t(
            'Both timeouts start with the last agent report. When a host goes offline, all its runners appear offline and the host receives no new jobs.',
          )
        }}
      </p>
      <form class="fields" method="post" action="/admin">
        <label>
          {{ t('Host timeout (seconds)') }}
          <input
            type="number"
            name="host_timeout_seconds"
            min="5"
            max="3600"
            :value="page.HostTimeoutSeconds"
            required
          />
        </label>
        <label>
          {{ t('Runner timeout (seconds)') }}
          <input
            type="number"
            name="runner_timeout_seconds"
            min="5"
            max="3600"
            :value="page.RunnerTimeoutSeconds"
            required
          />
        </label>
        <ActionButton name="action" value="timeouts">{{ t('Save timeouts') }}</ActionButton>
      </form>
      <small>{{ t('5 to 3600 seconds each, default 15 seconds.') }}</small>
    </section>
  </template>
  <section v-else-if="page.Title === 'Appearance'">
    <h2>{{ t('Browser preferences') }}</h2>
    <p>{{ t('Changes apply immediately and are saved in this browser.') }}</p>
    <Preferences expanded />
  </section>
  <Connections v-else-if="page.Title === 'GitHub access'" :page="page" />
  <div v-else-if="page.Title === 'Audit log'" class="table">
    <table>
      <thead>
        <tr>
          <th>{{ t('Time') }}</th>
          <th>Administrator</th>
          <th>{{ t('Action') }}</th>
          <th>{{ t('Target') }}</th>
          <th>{{ t('Detail') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(row, i) in page.History" :key="i">
          <td>{{ new Date(row.At).toISOString().slice(0, 19).replace('T', ' ') }} UTC</td>
          <td>{{ row.Actor }}</td>
          <td>{{ t(row.Action) }}</td>
          <td>
            <template v-if="['connection', 'test connection', 'repository', 'pilot'].includes(row.Action)">
              {{ t('GitHub App installation ID') }} {{ row.Target }}
            </template>
            <template v-else>{{ row.Target }}</template>
          </td>
          <td>{{ t(row.Detail) }}</td>
        </tr>
        <tr v-if="!page.History?.length">
          <td colspan="5">{{ t('No audit entries.') }}</td>
        </tr>
      </tbody>
    </table>
  </div>
  <section v-else-if="!page.Pilot">
    <h2 v-if="page.Title === 'Scheduling'">{{ t('New jobs') }}</h2>
    <p>{{ t('The controller is observing GitHub jobs.') }}</p>
    <template v-if="page.Managed">
      <p>{{ t('Connect an organization and configure a host to enable scheduling.') }}</p>
      <div class="items">
        <RouterLink to="/admin/configuration?section=github">GitHub Apps</RouterLink>
        <RouterLink to="/admin/configuration?section=hosts">{{ t('Host setup') }}</RouterLink>
      </div>
    </template>
    <p v-else>{{ t('Enable pilot scheduling in the controller configuration to use these settings.') }}</p>
  </section>
  <section v-else-if="page.Title === 'Scheduling'">
    <h2>{{ t('New jobs') }}</h2>
    <form class="inline" method="post" action="/admin">
      <span>{{ t(page.Paused ? 'New starts paused' : 'New starts enabled') }}</span>
      <ActionButton name="action" :value="page.Paused ? 'resume' : 'pause'">
        {{ t(page.Paused ? 'Resume starts' : 'Pause starts') }}
      </ActionButton>
    </form>
  </section>
  <template v-else-if="page.Title === 'Resource limits'">
    <p>
      {{
        t(
          'Limits apply to new starts. Leave parallel slots blank to inherit the configured limit. Cache budgets apply when namespaces become idle.',
        )
      }}
    </p>
    <div class="table settings-table">
      <table :aria-label="t('Resource limits')">
        <thead>
          <tr>
            <th>{{ t('Scope') }}</th>
            <th>{{ t('Target') }}</th>
            <th>{{ t('Parallel slots') }}</th>
            <th>{{ t('Reserves') }}</th>
            <th>{{ t('Cache') }}</th>
            <th>{{ t('Actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in page.Limits" :key="item.Scope + ':' + item.Name + ':' + item.Profile">
            <td>{{ t(item.Scope) }}</td>
            <td>
              <strong>{{ limitTarget(item) }}</strong>
            </td>
            <td :data-label="t('Parallel slots')">{{ item.Limits.parallel ?? t('Inherited') }}</td>
            <td :data-label="t('Reserves')">
              <div class="items">
                <span>{{ item.Limits.reserve_cpu ?? 0 }} CPU</span>
                <span>{{ item.Limits.reserve_ram ?? 0 }} B RAM</span>
                <span>{{ item.Limits.reserve_disk ?? 0 }} B {{ t('Disk') }}</span>
              </div>
            </td>
            <td :data-label="t('Cache')">
              <div class="items">
                <span>{{ item.Limits.cache_bytes ?? 0 }} B</span>
                <span>{{ item.Limits.cache_hours ?? 0 }} h</span>
              </div>
            </td>
            <td>
              <EditButton @click="editing = item" />
            </td>
          </tr>
          <tr v-if="!page.Limits?.length">
            <td colspan="6">{{ t('No resource limits available.') }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <SettingsDialog
      v-if="editing"
      :title="t(editing.Scope) + ' ' + limitTarget(editing)"
      action="limits"
      endpoint="/admin"
      :submit-label="t('Save policy')"
      @close="editing = undefined"
    >
      <input type="hidden" name="target" :value="editing.Name" />
      <input type="hidden" name="scope" :value="editing.Scope" />
      <input type="hidden" name="profile" :value="editing.Profile" />
      <div class="grid">
        <label v-for="[name, key, title] in fields" :key="key">
          {{ t(title) }}
          <input
            type="number"
            min="0"
            :autofocus="name === 'parallel'"
            :name="name"
            :value="editing.Limits[key] ?? (key === 'parallel' ? '' : 0)"
          />
        </label>
      </div>
      <label v-if="editing.Scope === 'host-profile'">
        {{ t('Clear host override') }}
        <input type="checkbox" name="remove" value="true" />
      </label>
    </SettingsDialog>
  </template>
</template>
