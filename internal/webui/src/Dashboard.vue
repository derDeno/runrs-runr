<script setup lang="ts">
import Button from 'primevue/button'
import InputText from 'primevue/inputtext'
import Tag from 'primevue/tag'
import { t } from './store'
import type { Dashboard } from './api'
import Jobs from './Jobs.vue'
import Runners from './Runners.vue'
import { reactive, ref } from 'vue'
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
const filtersOpen = ref(false)
// Count filters applied to the loaded results before the user edits them.
const activeFilters = Object.values(filters).filter(Boolean).length
</script>
<template>
  <template v-if="page.Title === 'Overview'">
    <div class="overview-heading">
      <h1>{{ t(page.Title) }}</h1>
      <Tag>{{ t(page.Pilot ? 'Pilot scheduling' : 'Observe only') }}</Tag>
      <Button class="secondary" :aria-label="t('Refresh')" @click="$emit('refresh')">
        <Icon name="history" />
        <span>{{ t('Refresh') }}</span>
      </Button>
    </div>
    <div class="metrics">
      <RouterLink to="/jobs?status=Queued">
        <span>{{ t('Queued') }}</span>
        <strong>{{ page.Queued }}</strong>
        <Icon name="clock" />
      </RouterLink>
      <RouterLink to="/jobs?status=In+progress">
        <span>{{ t('In progress') }}</span>
        <strong>{{ page.Running }}</strong>
        <Icon name="play" />
      </RouterLink>
      <RouterLink to="/jobs?status=Completed">
        <span>{{ t('Completed') }}</span>
        <strong>{{ page.Completed }}</strong>
        <Icon name="history" />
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
      <h2>{{ t('Jobs') }}</h2>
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
    <div class="table settings-table">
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
            <td data-label="GitHub App">{{ sync.App }}</td>
            <td :data-label="t('Last successful sync')">{{ t(sync.LastSuccess) }}</td>
          </tr>
          <tr v-if="!page.Sync?.length">
            <td colspan="3">{{ t('No GitHub organizations connected.') }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </template>
  <template v-else>
    <form class="filters card" method="get" :action="$route.path">
      <Button
        class="filter-toggle plain"
        aria-controls="filter-fields"
        :aria-expanded="filtersOpen"
        @click="filtersOpen = !filtersOpen"
      >
        <Icon name="sliders" />
        {{ t('Filters') }}
        <Tag v-if="activeFilters">{{ activeFilters }}</Tag>
        <Icon name="arrow" />
      </Button>
      <div id="filter-fields" class="fields" :class="{ expanded: filtersOpen }">
        <label v-for="key in keys" :key="key">
          {{ t(key) }}
          <InputText :name="key.toLowerCase()" v-model="filters[key]" />
        </label>
        <label v-if="page.Title === 'Jobs'">
          {{ t('Phase') }}
          <select name="status" v-model="filters.Status">
            <option value="">{{ t('All') }}</option>
            <option v-for="status in ['Queued', 'In progress', 'Completed']" :key="status" :value="status">
              {{ t(status) }}
            </option>
          </select>
        </label>
        <div class="filter-actions">
          <Button type="submit">{{ t('Filter') }}</Button>
          <RouterLink
            class="button secondary"
            :to="$route.path"
            @click="!Object.keys($route.query).length && $emit('refresh')"
          >
            {{ t('Reset') }}
          </RouterLink>
        </div>
      </div>
    </form>
    <Runners v-if="page.Title === 'Runners'" :page="page" />
    <template v-else-if="page.Title === 'Jobs'">
      <p class="filter-note">{{ t('Includes up to 50 completed jobs per repository.') }}</p>
      <Jobs :page="page" />
    </template>
    <div v-else-if="page.Pilot" class="table settings-table">
      <table :aria-label="t('Assignments')">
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
            <td :data-label="'Host / ' + t('Profile')">
              <RouterLink
                v-if="page.Managed && item.Host?.startsWith('vm:')"
                :to="'/admin/configuration?section=infrastructure&tab=instances#' + item.Host.slice(3)"
              >
                {{ item.Host }}
              </RouterLink>
              <span v-else>{{ item.Host }}</span>
              / {{ item.Profile }}
            </td>
            <td :data-label="t('Runner status')">
              <OnlineBadge
                v-if="item.Phase !== 'closed'"
                :online="item.RunnerOnline"
                :last-seen="item.RunnerLastSeen"
                :offline-since="item.RunnerOfflineSince"
              />
              <span v-else>—</span>
            </td>
            <td :data-label="t('Phase')">
              <div>
                <RouterLink :to="{ path: '/admin/runner', query: { id: item.ID } }">
                  {{ t(item.Phase) }}
                </RouterLink>
                <small v-if="item.Reason">{{ t(item.Reason) }}</small>
              </div>
            </td>
            <td :data-label="t('Runner / job ID')">{{ item.RunnerID || '—' }} / {{ item.JobID || '—' }}</td>
            <td :data-label="t('State changed')">{{ item.Updated }}</td>
          </tr>
          <tr v-if="!page.Assignments?.length">
            <td colspan="6">{{ t('No matching assignments.') }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <section v-else>
      {{ t('Assignments appear when pilot scheduling is enabled.') }}
      <RouterLink v-if="page.Managed" to="/admin/configuration?section=hosts">
        {{ t('Host setup') }}
      </RouterLink>
    </section>
  </template>
</template>
