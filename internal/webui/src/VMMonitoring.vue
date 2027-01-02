<script setup lang="ts">
import { computed, ref, watch, onUnmounted } from 'vue'
import Button from 'primevue/button'
import SettingsDialog from './SettingsDialog.vue'
import { t, useUI } from './store'
import type { Config, Infrastructure, MetricName, MonitorLimits } from './api'
const { data } = defineProps<{ data: Infrastructure }>()
defineEmits<{ refresh: [] }>()
const ui = useUI()
const report = computed(() => data.Monitoring)
const editing = ref(false)
const selected = ref('')
const automatic = ref(false)
const stale = ref(false)
let reading: AbortController | undefined
async function refreshSnapshot() {
  if (document.hidden || editing.value || ui.busy || reading || !report.value) return
  const previous = ui.page
  const request = new AbortController()
  reading = request
  const timer = window.setTimeout(() => request.abort(), 15000)
  try {
    const response = await fetch(
      '/api/admin/configuration?section=infrastructure&tab=monitoring&hours=' + report.value.Hours,
      { signal: request.signal, cache: 'no-store' },
    )
    if (!response.ok) throw new Error()
    const next: Config = await response.json()
    if (
      !next.Infrastructure?.Monitoring ||
      next.Infrastructure.Monitoring.Unavailable ||
      next.Title !== previous?.Title
    )
      throw new Error()
    if (!editing.value && !ui.busy && automatic.value && previous === ui.page && !request.signal.aborted) {
      ui.page = next
      stale.value = false
    }
  } catch {
    if (automatic.value) stale.value = true
  } finally {
    window.clearTimeout(timer)
    reading = undefined
  }
}
watch(automatic, (enabled, _, cleanup) => {
  if (!enabled) return
  const timer = window.setInterval(refreshSnapshot, 60000)
  cleanup(() => {
    window.clearInterval(timer)
    reading?.abort()
  })
})
onUnmounted(() => reading?.abort())
const metrics: MetricName[] = ['Wait', 'Clone', 'Boot', 'JIT', 'Job', 'Cleanup']
const fields: (keyof MonitorLimits)[] = [...metrics, 'Pending', 'Errors']
const names = {
  Wait: 'Queue wait',
  Clone: 'Clone duration',
  Boot: 'Boot to guest binding',
  JIT: 'JIT registration',
  Job: 'Job duration',
  Cleanup: 'VM cleanup',
  Pending: 'Oldest open task',
  Errors: 'Repeated failures',
  Unresolved: 'Unresolved VMs',
}
const kind = { Operation: 'Provider operation', Probe: 'Guest check', Job: 'GitHub job' }
const groups = computed(() => [
  ...Object.entries(report.value?.Pools ?? {}).map(([name, value]) => ({
    id: 'pool/' + name,
    label: t('Pool') + ' / ' + name,
    value,
  })),
  ...Object.entries(report.value?.Providers ?? {}).map(([name, value]) => ({
    id: 'provider/' + name,
    label: t('Provider') + ' / ' + name,
    value,
  })),
])
watch(groups, (options) => {
  if (selected.value && !options.some((g) => g.id === selected.value)) selected.value = ''
})
const current = computed(
  () => groups.value.find((g) => g.id === selected.value)?.value ?? report.value?.Total,
)
const measures = computed(() => metrics.map((key) => ({ key, stats: current.value?.Durations?.[key] })))
function elapsed(ms: number) {
  if (ms < 1000) return ms + ' ms'
  return (ms / 1000).toLocaleString(ui.lang, { maximumFractionDigits: 3 }) + ' s'
}
const timestamp = (at: number) => new Date(at).toLocaleString(ui.lang)
</script>
<template>
  <section>
    <div class="row">
      <h2>{{ t('Monitoring') }}</h2>
      <div class="items">
        <Button v-if="data.Thresholds" class="secondary" @click="editing = true">
          {{ t('Warning thresholds') }}
        </Button>
        <Button class="secondary" @click="$emit('refresh')">{{ t('Refresh') }}</Button>
      </div>
    </div>
    <nav class="items" :aria-label="t('Reporting period')">
      <RouterLink
        v-for="[hours, label] in [
          [1, 'Last hour'],
          [24, 'Last 24 hours'],
          [168, 'Last 7 days'],
        ] as const"
        :key="hours"
        :aria-current="report?.Hours === hours ? 'page' : undefined"
        :class="{ selected: report?.Hours === hours }"
        :to="{ query: { section: 'infrastructure', tab: 'monitoring', hours } }"
      >
        {{ t(label) }}
      </RouterLink>
    </nav>
    <p v-if="!report || report.Unavailable" role="status">
      {{ t('Monitoring data unavailable. Refresh to try again.') }}
    </p>
    <template v-else-if="current">
      <div class="items">
        <span>{{ t('Snapshot') }} {{ timestamp(report.At) }}</span>
        <label class="items">
          <input type="checkbox" v-model="automatic" name="monitor_refresh" />
          {{ t('Refresh every minute') }}
        </label>
      </div>
      <p v-if="stale" role="status" class="warning">
        {{ t('Refresh failed. Showing the previous snapshot.') }}
      </p>
      <p v-if="report.JobsUnavailable" role="status">{{ t('GitHub job metrics are unavailable.') }}</p>
      <p v-if="!groups.length">{{ t('No VM activity in this period.') }}</p>
      <template v-else>
        <label>
          {{ t('Scope') }}
          <select v-model="selected" name="monitor_scope">
            <option value="">{{ t('All pools') }}</option>
            <option v-for="g in groups" :key="g.id" :value="g.id">
              {{ g.label }} {{ g.value.Warnings?.length ? '⚠' : '' }}
            </option>
          </select>
        </label>
        <div v-if="current.Warnings?.length" class="items warning" role="status">
          <strong>{{ t('Warnings') }}</strong>
          <span v-for="key in current.Warnings" :key="key">{{ t(names[key]) }}</span>
        </div>
        <div v-if="!selected && groups.some((g) => g.value.Warnings?.length)" class="items">
          <Button
            v-for="group in groups.filter((g) => g.value.Warnings?.length)"
            :key="group.id"
            class="secondary"
            @click="selected = group.id"
          >
            {{ group.label }} ({{ group.value.Warnings?.map((key) => t(names[key])).join(', ') }})
          </Button>
        </div>
        <h3>{{ t('Current state') }}</h3>
        <div class="items">
          <span>
            {{ t('Allocated VMs') }}
            <strong>{{ current.Active }}</strong>
          </span>
          <span>
            {{ t('Unresolved VMs') }}
            <strong>{{ current.Unresolved }}</strong>
          </span>
          <span>
            {{ t('Open tasks') }}
            <strong>{{ current.Pending }}</strong>
          </span>
          <span v-if="current.Pending">
            {{ t('Oldest open task') }}
            <strong>{{ elapsed(current.OldestMS) }}</strong>
            <code>{{ current.OldestInstance }}</code>
          </span>
          <RouterLink to="/admin/configuration?section=infrastructure&tab=instances">
            {{ t('Instances') }}
          </RouterLink>
          <RouterLink to="/admin/configuration?section=infrastructure&tab=budgets">
            {{ t('Resource budgets') }}
          </RouterLink>
        </div>
        <p v-if="current.CapacityUnknown">{{ t('Reserved capacity is incomplete.') }}</p>
        <div v-else-if="current.Active" class="items">
          <strong>{{ t('Reserved capacity') }}</strong>
          <span>{{ current.CPUs }} vCPU</span>
          <span>{{ current.MemoryMiB }} MiB RAM</span>
          <span>{{ current.DiskGiB }} GiB {{ t('Disk') }}</span>
          <span>{{ current.Active }} IP</span>
        </div>
        <h3>{{ t('Durations') }}</h3>
        <p>
          {{
            t(
              'Only measurements ending in this period are counted. P95 is the time within which 95% of samples finished.',
            )
          }}
        </p>
        <div class="metrics">
          <table>
            <thead>
              <tr>
                <th scope="col">{{ t('Phase') }}</th>
                <th scope="col">{{ t('Samples') }}</th>
                <th scope="col">{{ t('Average') }}</th>
                <th scope="col">P95</th>
                <th scope="col">{{ t('Maximum') }}</th>
                <th scope="col">{{ t('P95 threshold') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="{ key, stats } in measures" :key="key">
                <th scope="row">{{ t(names[key]) }}</th>
                <td>{{ stats?.Count ?? 0 }}</td>
                <td>{{ stats ? elapsed(stats.Average) : '—' }}</td>
                <td>
                  <strong v-if="stats?.Warning" class="warning">
                    {{ t('High') }} {{ elapsed(stats.P95) }}
                  </strong>
                  <template v-else>{{ stats ? elapsed(stats.P95) : '—' }}</template>
                </td>
                <td>{{ stats ? elapsed(stats.Max) : '—' }}</td>
                <td>{{ data.Thresholds?.[key] ? elapsed(data.Thresholds[key] * 1000) : '—' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <h3>{{ t('Failures in this period') }}</h3>
        <div class="items">
          <span>
            {{ t('Provider operations') }}
            <strong>{{ current.OperationErrors }}</strong>
          </span>
          <span>
            {{ t('Guest checks') }}
            <strong>{{ current.ProbeErrors }}</strong>
          </span>
          <span>
            {{ t('GitHub jobs') }}
            <strong>{{ report.JobsUnavailable ? '—' : current.JobErrors }}</strong>
          </span>
        </div>
        <template v-if="current.Recent?.length">
          <h3>{{ t('Latest failures by VM') }}</h3>
          <ul>
            <li v-for="issue in current.Recent" :key="issue.Instance + issue.Kind">
              <div class="items">
                <strong>{{ t(kind[issue.Kind]) }}</strong>
                <span>{{ timestamp(issue.At) }}</span>
                <span>{{ issue.Provider }} / {{ issue.Pool }}</span>
                <RouterLink
                  v-if="data.Instances?.some((vm) => vm.ID === issue.Instance)"
                  :to="{
                    query: { section: 'infrastructure', tab: 'instances' },
                    hash: '#' + issue.Instance,
                  }"
                >
                  {{ issue.Instance }}
                </RouterLink>
                <code v-else>{{ issue.Instance }}</code>
                <RouterLink
                  v-if="issue.Assignment"
                  :to="{
                    query: { section: 'infrastructure', tab: 'diagnostics', match: issue.Assignment },
                  }"
                >
                  {{ t('Runner diagnostics') }} ({{ issue.Assignment }})
                </RouterLink>
                <span v-if="issue.Job">{{ t('Job') }} {{ issue.Job }}</span>
              </div>
            </li>
          </ul>
        </template>
      </template>
    </template>
    <SettingsDialog
      v-if="editing && data.Thresholds"
      :title="t('Warning thresholds')"
      action="infra-monitor"
      :submit-label="t('Save thresholds')"
      @close="editing = false"
    >
      <input type="hidden" name="name" value="monitoring" />
      <input type="hidden" name="version" value="0" />
      <input type="hidden" name="infra_revision" :value="data.Revision" />
      <p>
        {{
          t('Global display warnings only. Set a value to zero to disable it. Job limits stay unchanged.')
        }}
      </p>
      <p>{{ t('Durations use P95 in seconds. Failures are counted over the selected period.') }}</p>
      <label v-for="key in fields" :key="key">
        {{ t(names[key]) }} ({{ key === 'Errors' ? t('Count') : 's' }})
        <input
          type="number"
          min="0"
          :max="key === 'Errors' ? 10000 : 604800"
          required
          :name="key.toLowerCase()"
          :value="data.Thresholds[key]"
        />
      </label>
    </SettingsDialog>
  </section>
</template>
<style scoped>
.metrics {
  overflow-x: auto;
}
table {
  width: 100%;
  border-collapse: collapse;
  font-variant-numeric: tabular-nums;
}
th,
td {
  text-align: right;
  padding: 0.65rem 0.5rem;
  white-space: nowrap;
  border-bottom: 1px solid var(--line);
}
th:first-child {
  text-align: left;
  padding-left: 0;
}
.warning {
  color: var(--danger);
  font-weight: 600;
}
nav .selected {
  text-decoration: underline;
  font-weight: 700;
}
</style>
