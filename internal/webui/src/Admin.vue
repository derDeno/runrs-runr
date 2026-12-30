<script setup lang="ts">
import Checkbox from 'primevue/checkbox'
import InputText from 'primevue/inputtext'
import Tag from 'primevue/tag'
import ActionButton from './ActionButton.vue'
import EditButton from './EditButton.vue'
import { t } from './store'
import { shallowRef } from 'vue'
import SettingsDialog from './SettingsDialog.vue'
import type { Admin, Limit } from './api'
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
    <section class="controller-settings">
      <h2>Controller</h2>
      <dl class="items">
        <div>
          <dt>Version</dt>
          <dd>
            <details v-if="page.ControllerBuild?.revision">
              <summary :title="t('Show commit')">
                <code>{{ page.ControllerBuild.version || t('unknown') }}</code>
              </summary>
              <small>
                Commit
                <code>{{ page.ControllerBuild.revision }}</code>
              </small>
            </details>
            <code v-else>{{ page.ControllerBuild?.version || t('unknown') }}</code>
          </dd>
        </div>
        <div>
          <dt>{{ t('Management') }}</dt>
          <dd>
            {{ t(page.Managed ? 'Web interface' : 'Configuration files') }}
            <small v-if="!page.Managed">{{ t('For network, apps and runner profiles') }}</small>
          </dd>
        </div>
        <div v-if="page.Connections?.length">
          <dt>{{ t('GitHub organizations') }}</dt>
          <dd>
            <RouterLink to="/admin/github" class="items">
              <Tag v-for="item in page.Connections" :key="item.id">
                {{ item.organization }}
              </Tag>
            </RouterLink>
          </dd>
        </div>
      </dl>
      <form method="post" action="/admin" aria-labelledby="offline-timeouts">
        <div>
          <h3 id="offline-timeouts">{{ t('Offline timeouts') }}</h3>
          <p>
            {{
              t(
                'Both timeouts start at the last agent report. An offline host receives no new jobs and all its runners appear offline.',
              )
            }}
          </p>
        </div>
        <div class="timeout-fields">
          <div class="fields">
            <label>
              {{ t('Host (seconds)') }}
              <InputText
                type="number"
                name="host_timeout_seconds"
                min="5"
                max="3600"
                :model-value="String(page.HostTimeoutSeconds)"
                aria-describedby="timeout-range"
                required
              />
            </label>
            <label>
              {{ t('Runner (seconds)') }}
              <InputText
                type="number"
                name="runner_timeout_seconds"
                min="5"
                max="3600"
                :model-value="String(page.RunnerTimeoutSeconds)"
                aria-describedby="timeout-range"
                required
              />
            </label>
          </div>
          <small id="timeout-range">{{ t('5–3600 seconds per field (default 15 seconds)') }}</small>
          <ActionButton name="action" value="timeouts">{{ t('Save timeouts') }}</ActionButton>
        </div>
      </form>
    </section>
  </template>
  <section v-else-if="page.Title === 'Appearance'">
    <h2>{{ t('Browser preferences') }}</h2>
    <p>{{ t('Changes apply immediately and are saved in this browser.') }}</p>
    <Preferences expanded />
  </section>
  <Connections v-else-if="page.Title === 'GitHub access'" :page="page" />
  <div v-else-if="page.Title === 'Audit log'" class="table settings-table">
    <table :aria-label="t(page.Title)">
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
          <td data-label="Administrator">{{ row.Actor }}</td>
          <td :data-label="t('Action')">{{ t(row.Action) }}</td>
          <td :data-label="t('Target')">
            <template v-if="['connection', 'test connection', 'repository', 'pilot'].includes(row.Action)">
              {{ t('GitHub App installation ID') }} {{ row.Target }}
            </template>
            <template v-else>{{ row.Target }}</template>
          </td>
          <td :data-label="t('Detail')">{{ t(row.Detail) }}</td>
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
          <InputText
            type="number"
            min="0"
            :autofocus="name === 'parallel'"
            :name="name"
            :model-value="String(editing.Limits[key] ?? (key === 'parallel' ? '' : 0))"
          />
        </label>
      </div>
      <label v-if="editing.Scope === 'host-profile'">
        {{ t('Clear host override') }}
        <Checkbox binary name="remove" value="true" />
      </label>
    </SettingsDialog>
  </template>
</template>
