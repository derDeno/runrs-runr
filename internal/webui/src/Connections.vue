<script setup lang="ts">
import ActionButton from './ActionButton.vue'
import EditButton from './EditButton.vue'
import { t } from './store'
import SettingsDialog from './SettingsDialog.vue'
import { shallowRef } from 'vue'
import type { Admin, Connection } from './api'
import Icon from './Icon.vue'

defineProps<{ page: Admin }>()
const editing = shallowRef<Connection>()
</script>
<template>
  <RouterLink v-if="page.Managed" class="button" to="/admin/configuration?section=github">
    {{ t('Manage GitHub Apps') }}
    <Icon name="arrow" />
  </RouterLink>
  <p>
    {{
      t('GitHub assigns a unique installation ID to each connection between an app and an organization.')
    }}
    {{ t("Repository selection must match the runner group's access settings in GitHub.") }}
  </p>
  <div class="table settings-table">
    <table :aria-label="t('GitHub access')">
      <thead>
        <tr>
          <th>{{ t('Organization') }}</th>
          <th>GitHub App</th>
          <th>{{ t('Access') }}</th>
          <th v-if="page.Pilot">{{ t('pilot') }}</th>
          <th>{{ t('Repositories') }}</th>
          <th>{{ t('Actions') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="item in page.Connections" :key="item.id">
          <td>
            <strong>{{ item.organization }}</strong>
          </td>
          <td>
            {{ item.App }}
            <small>{{ t('GitHub App installation ID') }} {{ item.id }}</small>
          </td>
          <td>{{ t(item.State) }}</td>
          <td v-if="page.Pilot">{{ t(item.Pilot ? 'Pilot enabled' : 'Observe only') }}</td>
          <td :data-label="t('Repositories')">
            {{ item.Repos?.filter((repo) => repo.Selected).length ?? 0 }} / {{ item.Repos?.length ?? 0 }}
          </td>
          <td>
            <form class="inline actions" method="post" action="/admin">
              <input type="hidden" name="target" :value="item.id" />
              <ActionButton name="action" value="test connection">{{ t('Test connection') }}</ActionButton>
              <EditButton @click="editing = item" />
            </form>
          </td>
        </tr>
        <tr v-if="!page.Connections?.length">
          <td :colspan="page.Pilot ? 6 : 5">{{ t('No GitHub organizations connected.') }}</td>
        </tr>
      </tbody>
    </table>
  </div>
  <SettingsDialog
    v-if="editing"
    :title="t('GitHub access') + ' (' + editing.organization + ')'"
    @close="editing = undefined"
  >
    <form class="inline" method="post" action="/admin">
      <input type="hidden" name="target" :value="editing.id" />
      <label>
        {{ t('Access') }}
        <select autofocus name="value" :value="editing.State">
          <option v-for="status in ['active', 'paused', 'disconnected']" :key="status" :value="status">
            {{ t(status) }}
          </option>
        </select>
      </label>
      <ActionButton name="action" value="connection">{{ t('Save access') }}</ActionButton>
    </form>
    <form v-if="page.Pilot" class="inline" method="post" action="/admin">
      <input type="hidden" name="target" :value="editing.id" />
      <input type="hidden" name="value" :value="String(!editing.Pilot)" />
      <ActionButton name="action" value="pilot">
        {{ t(editing.Pilot ? 'Remove from pilot' : 'Enable pilot') }}
      </ActionButton>
    </form>
    <h3 v-if="editing.Repos?.length">{{ t('Repositories') }}</h3>
    <ul>
      <li v-for="repo in editing.Repos" :key="repo.id">
        <form class="inline repo" method="post" action="/admin">
          <input type="hidden" name="target" :value="editing.id" />
          <input type="hidden" name="repo" :value="repo.id" />
          <span>{{ repo.name }}</span>
          <input type="hidden" name="value" :value="String(!repo.Selected)" />
          <ActionButton name="action" value="repository">
            {{ t(repo.Selected ? 'Exclude repository' : 'Select repository') }}
          </ActionButton>
        </form>
      </li>
    </ul>
  </SettingsDialog>
</template>
