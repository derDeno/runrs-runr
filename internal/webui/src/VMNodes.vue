<script setup lang="ts">
import { ref, onMounted, onUnmounted } from 'vue'
import Button from 'primevue/button'
import SettingsDialog from './SettingsDialog.vue'
import ActionButton from './ActionButton.vue'
import { t, useUI } from './store'
import type { Config, Infrastructure, NodeStatus } from './api'
const { data } = defineProps<{ data: Infrastructure }>()
defineEmits<{ refresh: [] }>()
const ui = useUI()
const editing = ref(false)
const failed = ref(false)
let reading: AbortController | undefined
let timer: number
async function refresh() {
  if (document.hidden || ui.busy || ui.confirmation || editing.value || reading) return
  const page = ui.page
  const controller = new AbortController()
  reading = controller
  const timeout = window.setTimeout(() => controller.abort(), 9000)
  try {
    const response = await fetch('/api/admin/configuration?section=infrastructure&tab=nodes', {
      signal: controller.signal,
      cache: 'no-store',
    })
    if (!response.ok) throw new Error()
    const next: Config = await response.json()
    if (!next.Infrastructure?.NodeLimits || next.Title !== page?.Title) throw new Error()
    if (!ui.busy && !editing.value && !ui.confirmation && page === ui.page && !controller.signal.aborted) {
      ui.page = next
      failed.value = false
    }
  } catch {
    failed.value = true
  } finally {
    window.clearTimeout(timeout)
    reading = undefined
  }
}
onMounted(() => {
  timer = window.setInterval(refresh, 10000)
})
onUnmounted(() => {
  window.clearInterval(timer)
  reading?.abort()
})
function status(n: NodeStatus) {
  if (n.Maintenance) return 'Maintenance'
  if (failed.value) return 'Refresh failed'
  if (!n.Fresh) return data.NodeLimits?.RequireFresh ? 'Waiting for measurements' : 'Using bookings only'
  if (
    n.Load.CPUPercent >= (data.NodeLimits?.CPUPercent ?? 100) ||
    n.Load.FreeMiB <= n.PendingMiB + (data.NodeLimits?.ReserveMiB ?? 0)
  )
    return 'Load limit reached'
  return 'Available'
}
</script>
<template>
  <section>
    <div class="row">
      <h2>{{ t('Nodes') }}</h2>
      <div class="items">
        <Button v-if="data.NodeLimits" class="secondary" @click="editing = true">
          {{ t('Placement limits') }}
        </Button>
        <Button class="secondary" @click="$emit('refresh')">{{ t('Refresh') }}</Button>
      </div>
    </div>
    <p>
      {{
        t(
          'Host measurements refresh every 10 seconds and expire after 30 seconds. Limits apply to new clones and starts.',
        )
      }}
    </p>
    <p v-if="data.NodeLimits" class="items">
      <span>{{ t('CPU threshold') }} {{ data.NodeLimits.CPUPercent }}%</span>
      <span>{{ t('Memory reserve') }} {{ data.NodeLimits.ReserveMiB }} MiB</span>
      <span>
        {{
          t(
            data.NodeLimits.RequireFresh
              ? 'Fresh measurements required'
              : 'Use bookings if measurements are missing',
          )
        }}
      </span>
    </p>
    <p v-if="!data.Nodes?.length">{{ t('No nodes configured.') }}</p>
    <ul v-else>
      <li v-for="n in data.Nodes" :key="n.Provider">
        <div class="row">
          <strong>{{ data.Providers[n.Provider]?.Node }} ({{ data.Providers[n.Provider]?.Scope }})</strong>
          <strong role="status">{{ t(status(n)) }}</strong>
        </div>
        <p v-if="n.At" class="items">
          <span>CPU {{ n.Load.CPUPercent.toFixed(1) }}% ({{ n.Load.CPUs }})</span>
          <span>{{ t('Available memory') }} {{ n.Load.FreeMiB }} / {{ n.Load.TotalMiB }} MiB</span>
          <span>{{ t('Last measurement') }} {{ new Date(n.At).toLocaleString() }}</span>
          <span v-if="!n.Fresh">{{ t('Outdated measurement') }}</span>
        </p>
        <p v-else>{{ t('No measurements available') }}</p>
        <p v-if="n.Booked.Instances >= 0" class="items">
          <span>{{ t('Instances') }} {{ n.Booked.Instances }}</span>
          <span>{{ t('Open assignments') }} {{ n.Busy }}</span>
          <span>
            {{ t('Booked') }} {{ n.Booked.CPUs }} vCPU, {{ n.Booked.MemoryMiB }} MiB RAM,
            {{ n.Booked.DiskGiB }} GiB
          </span>
          <span>{{ t('Memory pending') }} {{ n.PendingMiB }} MiB</span>
        </p>
        <p v-else>{{ t('Inventory unavailable') }}</p>
        <form method="post" action="/admin/configuration" class="items">
          <input type="hidden" name="name" :value="n.Provider" />
          <input type="hidden" name="version" :value="data.Providers[n.Provider]?.Revision" />
          <input type="hidden" name="infra_revision" :value="data.Revision" />
          <ActionButton
            name="action"
            :value="n.Maintenance ? 'infra-reopen' : 'infra-maintain'"
            :disabled="data.RestoreLocked"
            :data-confirm="
              t(
                n.Maintenance
                  ? 'Allow new clones, starts and jobs on this node again?'
                  : 'Block new work across all pools on this node and permanently delete unused automatic VMs? Running jobs can finish.',
              )
            "
            :data-confirm-subject="
              data.Providers[n.Provider]?.Scope + ' / ' + data.Providers[n.Provider]?.Node
            "
          >
            {{ t(n.Maintenance ? 'End maintenance' : 'Start maintenance') }}
          </ActionButton>
        </form>
      </li>
    </ul>
    <SettingsDialog
      v-if="editing && data.NodeLimits"
      :title="t('Placement limits')"
      action="infra-node-limits"
      :submit-label="t('Save')"
      @close="editing = false"
    >
      <input type="hidden" name="name" value="nodes" />
      <input type="hidden" name="version" value="0" />
      <input type="hidden" name="infra_revision" :value="data.Revision" />
      <label>
        {{ t('CPU threshold') }} (%)
        <input
          type="number"
          min="1"
          max="100"
          required
          name="cpu_percent"
          :value="data.NodeLimits.CPUPercent"
        />
      </label>
      <label>
        {{ t('Memory reserve') }} (MiB)
        <input
          type="number"
          min="0"
          max="1048576"
          required
          name="reserve_mib"
          :value="data.NodeLimits.ReserveMiB"
        />
      </label>
      <label class="items">
        <input type="checkbox" name="require_fresh" value="yes" :checked="data.NodeLimits.RequireFresh" />
        {{ t('Fresh measurements required') }}
      </label>
      <p>
        {{
          t('These limits apply to all managed VM nodes. Older SSH helpers may not report measurements.')
        }}
      </p>
    </SettingsDialog>
  </section>
</template>
