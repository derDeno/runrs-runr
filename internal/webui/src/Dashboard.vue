<script setup lang="ts">
import { t } from './store'
import type { Dashboard } from './api'
import Jobs from './Jobs.vue'
import Runners from './Runners.vue'
import { reactive } from 'vue'
import Icon from './Icon.vue'
import OnlineBadge from './OnlineBadge.vue'

const { page } = defineProps<{ page: Dashboard }>()
const filters = reactive({
  Organization: page.Organization,
  Repository: page.Repository,
  Host: page.Host,
  Profile: page.Profile,
  Status: page.Status,
})
defineEmits<{ refresh: [] }>()
const keys = ['Organization', 'Repository', 'Host', 'Profile'] as const
</script>
<template>
  <template v-if="page.Title === 'Overview'">
    <div class="row">
      <span class="tag">{{ t(page.Pilot ? 'Pilot scheduling' : 'Observe only') }}</span>
      <RouterLink to="/" @click.prevent="$emit('refresh')">
        <Icon name="history" />
        {{ t('Refresh') }}
      </RouterLink>
    </div>
    <div class="metrics">
      <RouterLink to="/jobs?status=Queued">
        <Icon name="clock" />
        {{ t('Queued') }}
        <strong>{{ page.Queued }}</strong>
      </RouterLink>
      <RouterLink to="/jobs?status=In+progress">
        <Icon name="play" />
        {{ t('In progress') }}
        <strong>{{ page.Running }}</strong>
      </RouterLink>
      <RouterLink to="/jobs?status=Completed">
        <Icon name="check" />
        {{ t('Completed') }}
        <strong>{{ page.Completed }}</strong>
      </RouterLink>
    </div>
    <section v-if="page.Managed && !page.Sync?.length" class="welcome">
      <div>
        <h2>{{ t('Connect your first runner') }}</h2>
        <p>{{ t('Start with the controller addresses, then connect GitHub and add a host.') }}</p>
        <RouterLink class="button" to="/admin/configuration">
          {{ t('Set up controller') }}
          <Icon name="arrow" />
        </RouterLink>
      </div>
      <img src="/assets/cluster.svg" alt="" />
    </section>
    <div class="row">
      <h2>{{ t('Job queue') }}</h2>
      <RouterLink to="/jobs">
        {{ t('All jobs') }}
        <Icon name="arrow" />
      </RouterLink>
    </div>
    <Jobs :page="page" />
    <div class="row">
      <h2>{{ t('GitHub sync') }}</h2>
      <RouterLink to="/admin/github">
        {{ t('GitHub access') }}
        <Icon name="arrow" />
      </RouterLink>
    </div>
    <div class="table">
      <table :aria-label="t('GitHub sync')">
        <thead>
          <tr>
            <th>{{ t('Organization') }}</th>
            <th>GitHub App</th>
            <th>{{ t('Last successful sync') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="sync in page.Sync" :key="sync.Installation">
            <td>{{ sync.Organization }}</td>
            <td>{{ sync.App }}</td>
            <td>{{ t(sync.LastSuccess) }}</td>
          </tr>
          <tr v-if="!page.Sync?.length">
            <td colspan="3">{{ t('No GitHub organizations connected.') }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </template>
  <template v-else>
    <form class="fields card" method="get" :action="$route.path">
      <label v-for="key in keys" :key="key">
        {{ t(key) }}
        <input :name="key.toLowerCase()" v-model="filters[key]" />
      </label>
      <label v-if="page.Title === 'Job queue'">
        Status
        <select name="status" v-model="filters.Status">
          <option value="">{{ t('All') }}</option>
          <option v-for="status in ['Queued', 'In progress', 'Completed']" :key="status" :value="status">
            {{ t(status) }}
          </option>
        </select>
      </label>
      <button>{{ t('Filter') }}</button>
      <RouterLink
        class="button secondary"
        :to="$route.path"
        @click="!Object.keys($route.query).length && $emit('refresh')"
      >
        {{ t('Reset') }}
      </RouterLink>
    </form>
    <Runners v-if="page.Title === 'Runners'" :page="page" />
    <template v-else-if="page.Title === 'Job queue'">
      <p>{{ t('Includes up to 50 completed jobs per repository.') }}</p>
      <Jobs :page="page" />
    </template>
    <div v-else-if="page.Pilot" class="table">
      <table>
        <thead>
          <tr>
            <th>{{ t('Organization') }}</th>
            <th>Host / {{ t('Profile') }}</th>
            <th>{{ t('Runner status') }}</th>
            <th>{{ t('Phase') }}</th>
            <th>{{ t('Runner / job ID') }}</th>
            <th>{{ t('State changed') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in page.Assignments" :key="item.ID">
            <td>{{ item.Organization }}</td>
            <td>{{ item.Host }} / {{ item.Profile }}</td>
            <td>
              <OnlineBadge
                v-if="item.Phase !== 'closed'"
                :online="item.RunnerOnline"
                :last-seen="item.RunnerLastSeen"
                :offline-since="item.RunnerOfflineSince"
              />
              <span v-else>—</span>
            </td>
            <td>
              <RouterLink :to="{ path: '/admin/runner', query: { id: item.ID } }">
                {{ t(item.Phase) }}
              </RouterLink>
              <small v-if="item.Reason">{{ t(item.Reason) }}</small>
            </td>
            <td>{{ item.RunnerID || '—' }} / {{ item.JobID || '—' }}</td>
            <td>{{ item.Updated }}</td>
          </tr>
          <tr v-if="!page.Assignments?.length">
            <td colspan="6">{{ t('No matching assignments.') }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <section v-else>
      {{ t('Assignments appear when pilot scheduling is enabled.') }}
      <RouterLink to="/admin/scheduling">{{ t('Scheduling') }}</RouterLink>
    </section>
  </template>
</template>
