<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import Button from 'primevue/button'
import SettingsDialog from './SettingsDialog.vue'
import ActionButton from './ActionButton.vue'
import { t, useUI } from './store'
import type { DiagnosticEntry, Infrastructure } from './api'
const { data } = defineProps<{ data: Infrastructure }>()
defineEmits<{ refresh: [] }>()
const ui = useUI()
const route = useRoute()
const report = computed(() => data.Diagnostics)
const match = computed(() => String(route.query.match ?? ''))
const editing = ref(false)
const days = ref(data.Diagnostics?.Days ?? 14)
const format = (ms: number) => new Date(ms).toLocaleString(ui.lang)
const advise = {
  launch: 'Runner launch failed. Check Runner.Listener and its execution permissions.',
  disk: 'Storage error. Check free space, quotas and filesystem expansion.',
  memory: 'Memory pressure. Check VM memory and job limits.',
  dns: 'Name resolution error. Check guest DNS configuration.',
  tls: 'TLS error. Check the guest clock and trusted certificates.',
  access: 'Access error. Check file permissions and GitHub access.',
  timeout: 'Timeout. Check service availability and the configured limits.',
  connection: 'Connection error. Check routing, proxy and firewall rules.',
  other: 'Unclassified runner error. Check the job in GitHub.',
}
function editRetention(n: number) {
  days.value = n
  editing.value = true
}
function status(d: DiagnosticEntry) {
  if (d.Interrupted) return 'Guest session interrupted'
  if (d.Incomplete) return 'Final report missing'
  if (d.TimedOut) return 'Guest job time limit reached'
  if (d.JobFailed) return 'GitHub job failed'
  if (d.Stop) return d.Ended ? 'Runner stopped' : 'Stop requested'
  if (d.Exit !== null) return d.Exit === 0 ? 'Runner exited normally' : 'Runner exited with an error'
  return d.Running ? 'Runner active' : 'Launch requested'
}
const url = (page: number) => ({
  query: { section: 'infrastructure', tab: 'diagnostics', match: match.value, page },
})
</script>
<template>
  <section>
    <div class="row">
      <h2>{{ t('Runner diagnostics') }}</h2>
      <div class="items">
        <Button
          v-if="report && !report.Unavailable && !data.RestoreLocked"
          class="secondary"
          @click="editRetention(report.Days)"
        >
          {{ t('Retention settings') }}
        </Button>
        <Button class="secondary" @click="$emit('refresh')">{{ t('Refresh') }}</Button>
      </div>
    </div>
    <p v-if="!report || report.Unavailable" role="status">
      {{ t('Runner diagnostics are unavailable. Check the VM pool configuration.') }}
    </p>
    <template v-else>
      <p>
        {{ t('Retention (days)') }} {{ report.Days }}.
        {{
          t(
            'Up to 10,000 assignments. Only timestamps, identifiers, exit codes and diagnostic categories are retained here.',
          )
        }}
      </p>
      <p>{{ t('Guest reports are advisory. Verify the job outcome in GitHub.') }}</p>
      <form class="inline items" method="get" action="/admin/configuration">
        <input type="hidden" name="section" value="infrastructure" />
        <input type="hidden" name="tab" value="diagnostics" />
        <label>
          {{ t('Pool name, VM ID, assignment ID or job ID') }}
          <input type="search" name="match" :value="match" maxlength="128" />
        </label>
        <ActionButton>{{ t('Filter') }}</ActionButton>
        <RouterLink v-if="match" :to="{ query: { section: 'infrastructure', tab: 'diagnostics' } }">
          {{ t('Clear filter') }}
        </RouterLink>
      </form>
      <p v-if="report.JobsUnavailable">{{ t('GitHub job metrics are unavailable.') }}</p>
      <p v-if="!report.Entries?.length">
        {{ t('No matching runner diagnostics in the retention period.') }}
      </p>
      <ul>
        <li v-for="d in report.Entries" :key="d.Assignment">
          <div class="row">
            <strong>{{ t(status(d)) }}</strong>
            <span>{{ format(d.Changed) }}</span>
          </div>
          <div class="items">
            <span>{{ d.Provider }} / {{ d.Pool }} ({{ t('Revision') }} {{ d.PoolRevision }})</span>
            <code>{{ d.Instance }}</code>
            <span v-if="d.ExternalID && d.ExternalID !== d.Instance">VM {{ d.ExternalID }}</span>
            <RouterLink :to="{ path: '/admin/runner', query: { id: d.Assignment } }">
              {{ d.Assignment }}
            </RouterLink>
            <span v-if="d.Job">{{ t('Job') }} {{ d.Job }}</span>
            <span v-if="d.Exit !== null">{{ t('Exit code') }} {{ d.Exit }}</span>
          </div>
          <p v-if="d.Interrupted || d.Incomplete">
            {{ t('Check the VM and runner registration before recovery.') }}
          </p>
          <p v-if="d.TimedOut && status(d) !== 'Guest job time limit reached'">
            {{ t('Guest job time limit reached') }}
          </p>
          <p v-if="d.JobFailed && status(d) !== 'GitHub job failed'">{{ t('GitHub job failed') }}</p>
          <p v-for="code in d.Categories" :key="code">{{ t(advise[code]) }}</p>
          <small v-if="!d.Checked">{{ t('No filtered guest report received.') }}</small>
          <small v-else-if="!d.Found">{{ t('No new runner log was readable.') }}</small>
          <small v-else-if="!d.Categories?.length">
            {{ t('No error category detected in the sampled logs.') }}
          </small>
          <p v-if="d.Partial">{{ t('Some log data could not be inspected within the safety limits.') }}</p>
          <details>
            <summary>{{ t('Runner timeline') }}</summary>
            <div class="items">
              <span>{{ t('Generation') }} {{ d.Generation }}</span>
              <span>{{ t('Launch requested') }} {{ format(d.Started) }}</span>
              <span v-if="d.Running">{{ t('Runner active') }} {{ format(d.Running) }}</span>
              <span v-if="d.Stop">{{ t('Stop requested') }} {{ format(d.Stop) }}</span>
              <span v-if="d.Ended">
                {{ t(d.Interrupted ? 'Guest session interrupted' : 'Exit reported') }} {{ format(d.Ended) }}
              </span>
            </div>
          </details>
        </li>
      </ul>
      <nav v-if="report.Page > 1 || report.More" class="items" :aria-label="t('Runner diagnostics')">
        <RouterLink v-if="report.Page > 1" :to="url(report.Page - 1)">{{ t('Previous') }}</RouterLink>
        <span>{{ t('Page') }} {{ report.Page }}</span>
        <RouterLink v-if="report.More" :to="url(report.Page + 1)">{{ t('Next') }}</RouterLink>
      </nav>
      <SettingsDialog v-if="editing" :title="t('Retention settings')" @close="editing = false">
        <form method="post" action="/admin/configuration">
          <input type="hidden" name="name" value="diagnostics" />
          <input type="hidden" name="version" value="0" />
          <input type="hidden" name="infra_revision" :value="data.Revision" />
          <input type="hidden" name="policy_revision" :value="report.Revision" />
          <label>
            {{ t('Retention (days)') }}
            <input name="days" type="number" min="1" max="90" required v-model.number="days" />
          </label>
          <p>{{ t('Applies to all VM pools. Existing backups and assignment history are unaffected.') }}</p>
          <div class="items">
            <ActionButton
              name="action"
              value="infra-retention"
              :data-confirm="
                days < report.Days
                  ? t('Shorten retention and permanently delete older diagnostic entries now?')
                  : undefined
              "
            >
              {{ t('Save retention') }}
            </ActionButton>
            <Button type="button" class="secondary" @click="editing = false">{{ t('Cancel') }}</Button>
          </div>
        </form>
      </SettingsDialog>
    </template>
  </section>
</template>
