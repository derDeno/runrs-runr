<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import Button from 'primevue/button'
import SettingsDialog from './SettingsDialog.vue'
import ActionButton from './ActionButton.vue'
import EditButton from './EditButton.vue'
import { admissionReasons, lifecycleFields } from './lifecycle'
import { trustName } from './guestTrust'
import VMDiagnostics from './VMDiagnostics.vue'
import VMMonitoring from './VMMonitoring.vue'
import VMNodes from './VMNodes.vue'
import TemplateManifest from './TemplateManifest.vue'
import LibvirtForm from './LibvirtForm.vue'
import VMProviderForm from './VMProviderForm.vue'
import VMPoolForm from './VMPoolForm.vue'
import VMPoolUpdate from './VMPoolUpdate.vue'
import { t } from './store'
import type { Config, Infrastructure, VMInstance, VMPool } from './api'
const { page, data } = defineProps<{ page: Config; data: Infrastructure }>()
defineEmits<{ refresh: [] }>()
const tabs = {
  providers: 'Providers',
  templates: 'Templates',
  pools: 'Runner pools',
  instances: 'Instances',
  monitoring: 'Monitoring',
  diagnostics: 'Runner diagnostics',
  nodes: 'Nodes',
  budgets: 'Resource budgets',
  recovery: 'Recovery',
}
const route = useRoute()
const tab = computed(() => String(route.query.tab || 'providers'))
const link = (tab: string) => '/admin/configuration?section=infrastructure&tab=' + tab
const providers = computed(() => Object.values(data.Providers))
const clusters = computed(() => Array.from(new Map(providers.value.map((p) => [p.Scope, p])).values()))
const budgetProvider = computed(() => (editing.value ? data.Providers[editing.value] : undefined))
const dimensions = [
  ['Instances', 'instances', 'Instances', 10000],
  ['Creating', 'creating', 'Parallel starts', 64],
  ['CPUs', 'cpus', 'vCPU', 16777216],
  ['MemoryMiB', 'memory', 'RAM (MiB)', 1099511627776],
  ['DiskGiB', 'disk', 'Disk (GiB)', 1099511627776],
  ['IPs', 'ips', 'IP addresses', 10000],
] as const
const reports = computed(
  () => data.Review?.Entries ?? Object.values(data.Recovery ?? {}).flatMap((rows) => rows ?? []),
)
const approved = computed(() =>
  providers.value.filter(
    (p) => !p.Locked && (p.Approved || (p.Manifest && p.Checked && (p.Kind === 'libvirt' || p.ACLTokenID))),
  ),
)
const connected = computed(() =>
  page.Apps?.some((a) => a.Installations?.some((i) => i.runner_group_id > 0)),
)
const editing = ref<string>()
const rolling = computed(() => !!editing.value && !!data.Pools[editing.value]?.Enabled)
const followers = (provider: string) =>
  Object.entries(data.Updates ?? {})
    .filter(([, u]) => u.Follow && u.Draft?.Connection.ID === provider)
    .map(([name]) => name)
const driver = ref('proxmox')
const kvmAvailable = computed(
  () => data.LibvirtAvailable || Object.keys(data.LibvirtRemotes ?? {}).length > 0,
)
const local = computed(() =>
  editing.value ? data.Providers[editing.value]?.Kind === 'libvirt' : driver.value === 'libvirt',
)
const instance = (pool: VMPool) => data.Instances?.find((i) => i.ID === pool.InstanceID)
const valid = (pool: VMPool) =>
  [pool, ...(pool.Alternatives ?? [])].every((target) =>
    approved.value.some(
      (p) =>
        p.Name === target.Connection.ID &&
        p.Revision === target.ProviderRevision &&
        (p.Approved || pool.TemplateTest),
    ),
  )
const ops: Record<string, string> = {
  configure: 'Apply hardware',
  resize: 'Grow disk',
  start: 'Start VM',
  run: 'Start guest session',
  cancel: 'Cancel session',
  stop: 'Shut down VM',
  'force-stop': 'Force stop',
  delete: 'Delete VM',
  status: 'Check task',
  reconcile: 'Reconcile registration',
}
function actions(vm: VMInstance) {
  const p = data.Pools[vm.Pool]
  if (!p || (!p.Automatic && vm.ID !== p.InstanceID)) return []
  const session =
    vm.Progress &&
    [
      'Waiting for runner shutdown',
      'Checking template',
      'Guest connected',
      'Waiting for guest',
      'Remove guest file access',
    ].includes(vm.Progress)
  if (session) return ['cancel']
  if (p.Kind === 'libvirt' || vm.AccessPending) return []
  if (p.Automatic && (p.Enabled || p.Draining)) return []
  if (!valid(p) || vm.State === 'deleted' || vm.State === 'quarantined') return []
  if (vm.Pending) return ['status']
  const launch = p.Enabled && !page.Paused && !data.RestoreLocked
  if (data.RestoreLocked) return []
  if (vm.State === 'running')
    return [...(launch && !vm.Consumed && !vm.Assignment ? ['run'] : []), 'stop', 'force-stop']
  if (vm.State === 'stopped' && vm.Assignment && vm.Phase !== 'closed') return ['reconcile']
  const next: Record<string, string> = { cloned: 'configure', configured: 'resize', prepared: 'start' }
  return [...(launch && next[vm.State] ? [next[vm.State]] : []), 'delete']
}
function cacheDecision(vm: VMInstance) {
  if (vm.CacheDecision === 'mirror') return t('Using Playwright cache')
  if (vm.CacheDecision === 'direct') return t('Direct Playwright downloads')
  if (vm.CacheDecision === 'waiting') return t('Waiting for Playwright cache')
  return t('Registration blocked by cache policy')
}
function timings(vm: VMInstance) {
  return Object.entries({
    'Clone duration': vm.CloneMS,
    'Start duration': vm.StartMS,
    'JIT registration': vm.JITMS,
    'Deletion duration': vm.DeleteMS,
    'Open task age': vm.PendingMS,
  }).filter((entry): entry is [string, number] => entry[1] != null && entry[1] >= 0)
}
function addProvider() {
  driver.value = 'proxmox'
  editing.value = ''
}
function ask(op: string) {
  if (op === 'status') return undefined
  if (op === 'delete') return t('Permanently delete this VM and its system disk?')
  if (op === 'force-stop') return t('Force this VM off? Unsaved data may be lost.')
  if (op === 'run') return t('Open the guest listener on TCP 9443 and allow one GitHub JIT registration?')
  return t('Run this operation on the selected VM?')
}
</script>
<template>
  <nav class="items vm-tabs" :aria-label="t('Infrastructure')">
    <RouterLink
      v-for="(title, key) in tabs"
      :key="key"
      :to="link(key)"
      :class="{ selected: tab === key }"
      :aria-current-value="tab === key ? 'page' : 'false'"
    >
      {{ t(title) }}
    </RouterLink>
  </nav>
  <p v-if="data.RestoreLocked">{{ t('Infrastructure writes are blocked pending recovery.') }}</p>
  <p v-if="data.Retrying?.length">{{ t('Automatic retry pending for') }} {{ data.Retrying.join(', ') }}</p>
  <VMMonitoring v-if="tab === 'monitoring'" :data="data" @refresh="$emit('refresh')" />
  <VMDiagnostics v-else-if="tab === 'diagnostics'" :data="data" @refresh="$emit('refresh')" />
  <VMNodes v-else-if="tab === 'nodes'" :data="data" @refresh="$emit('refresh')" />
  <section v-else-if="tab === 'budgets'">
    <h2>{{ t('Resource budgets') }}</h2>
    <p>
      {{
        t(
          'Used / limit across all pools with the same cluster ID. A dash means no shared limit is configured.',
        )
      }}
    </p>
    <p v-if="!clusters.length">{{ t('Add provider') }}</p>
    <ul>
      <li v-for="p in clusters" :key="p.Scope">
        <div class="row">
          <strong>{{ p.Scope }}</strong>
          <EditButton @click="editing = p.Name" />
        </div>
        <div class="items">
          <span v-for="[key, , label] in dimensions" :key="key">
            {{ t(label) }} {{ data.Usage?.[p.Scope]?.[key] ?? '?' }} /
            {{ data.Budgets?.[p.Scope]?.[key] ?? '–' }}
          </span>
        </div>
      </li>
    </ul>
    <SettingsDialog
      v-if="budgetProvider"
      :title="t('Resource budgets') + ' / ' + budgetProvider.Scope"
      action="infra-budget"
      :submit-label="t('Save budget')"
      @close="editing = undefined"
    >
      <input type="hidden" name="name" :value="budgetProvider.Name" />
      <input type="hidden" name="version" :value="budgetProvider.Revision" />
      <input type="hidden" name="infra_revision" :value="data.Revision" />
      <label v-for="[key, name, label, max] in dimensions" :key="key">
        {{ t(label) }}
        <input
          type="number"
          :name="name"
          min="1"
          :max="max"
          required
          :value="data.Budgets?.[budgetProvider.Scope]?.[key]"
        />
      </label>
    </SettingsDialog>
  </section>
  <section v-else-if="tab === 'recovery'">
    <div class="row">
      <h2>{{ t('Recovery') }}</h2>
      <Button class="secondary" @click="$emit('refresh')">{{ t('Refresh') }}</Button>
    </div>
    <p v-if="data.RestoreLocked">
      {{
        t(
          'Stop the previous controller. Check the inventory against the providers and GitHub. Untracked VMs remain untouched.',
        )
      }}
    </p>
    <p v-else-if="!Object.keys(data.Recovery ?? {}).length">{{ t('No pending recovery checks.') }}</p>
    <p v-else>{{ t('Checking pools') }} {{ Object.keys(data.Recovery ?? {}).join(', ') }}</p>
    <ul>
      <li v-for="e in reports" :key="e.Pool + '/' + e.Provider + '/' + (e.Instance || e.VMID)">
        <div class="items">
          <strong>{{ e.Pool }}</strong>
          <span v-if="e.Provider">{{ e.Provider }}</span>
          <span v-if="e.VMID">{{ e.Node }} / {{ e.VMID }}</span>
          <span>{{ e.Instance }}</span>
          <span>{{ t(e.Reason) }}</span>
          <span v-if="e.State">{{ t(e.State) }}</span>
        </div>
        <small v-if="e.Assignment" class="items">
          <span>{{ e.Assignment }} ({{ t(e.Phase) }})</span>
          <span v-if="e.Runner">Runner {{ e.Runner }} {{ t(e.RunnerStatus) }}</span>
          <span v-if="e.Busy">{{ t('Busy') }}</span>
          <span v-if="e.Job">Job {{ e.Job }} {{ e.Finished ? t('Completed') : '' }}</span>
        </small>
      </li>
    </ul>
    <p v-if="data.RestoreLocked && !page.Paused">
      {{ t('Pause scheduling before checking the inventory.') }}
    </p>
    <p v-else-if="data.Review && !data.Review.Ready">
      {{ t('Resolve outstanding checks and review again.') }}
    </p>
    <form v-if="data.RestoreLocked" class="inline items" method="post" action="/admin/configuration">
      <input type="hidden" name="infra_revision" :value="data.Revision" />
      <ActionButton name="action" value="infra-review" :disabled="!page.Paused">
        {{ t('Check inventory') }}
      </ActionButton>
      <template v-if="data.Review?.Ready">
        <input type="hidden" name="ticket" :value="data.Review.Token" />
        <ActionButton
          name="action"
          value="infra-release"
          :disabled="!page.Paused"
          :data-confirm="
            t(
              'Confirm that the previous controller is stopped and the inventory has been checked. Allow cleanup again? Scheduling stays paused.',
            )
          "
        >
          {{ t('Release restore lock') }}
        </ActionButton>
      </template>
    </form>
  </section>
  <section v-else-if="tab === 'providers'">
    <div class="row">
      <h2>{{ t('VM providers') }}</h2>
      <Button aria-haspopup="dialog" @click="addProvider">
        {{ t('Add provider') }}
      </Button>
    </div>
    <p>
      {{
        t(
          'Save a restricted connection, check its permissions and approve the template before creating a pool.',
        )
      }}
    </p>
    <ul>
      <li v-for="p in providers" :key="p.Name">
        <div class="row">
          <div>
            <strong>{{ p.Name }}</strong>
            ({{ t(p.Locked ? 'Locked' : p.Checked ? 'Verified' : 'Not checked') }})
            <small>{{ p.Endpoint }}</small>
          </div>
          <form class="inline items" method="post" action="/admin/configuration">
            <input type="hidden" name="infra_revision" :value="data.Revision" />
            <input type="hidden" name="version" :value="p.Revision" />
            <input type="hidden" name="name" :value="p.Name" />
            <EditButton v-if="!p.Locked" @click="editing = p.Name" />
            <ActionButton v-if="!p.Locked" class="secondary" name="action" value="infra-provider-check">
              {{ t('Check connection') }}
            </ActionButton>
            <ActionButton
              class="secondary"
              name="action"
              :value="p.Locked ? 'infra-provider-unlock' : 'infra-provider-lock'"
              :data-confirm-subject="p.Name"
              :data-confirm="
                p.Locked
                  ? t('Unlock this provider? Pools stay paused.')
                  : t('Lock the provider and pause its pools?')
              "
            >
              {{ t(p.Locked ? 'Unlock' : 'Lock') }}
            </ActionButton>
          </form>
        </div>
        <div class="items">
          <span>{{ p.Scope }} / {{ p.Node }}</span>
          <span v-if="p.Kind === 'libvirt'">libvirt/KVM (VirtIO)</span>
          <span v-else>
            {{ t(p.ACLTokenID ? 'Automatic guest file access' : 'Manual guest file access') }}
          </span>
          <span v-if="p.ResourcePool">{{ p.ResourcePool }}</span>
          <span v-if="p.Kind === 'libvirt'">{{ p.Bridge }}</span>
          <span v-else>{{ p.Bridge }} (VLAN {{ p.VLAN }})</span>
          <span v-if="p.Kind !== 'libvirt'">
            VMID {{ p.VMID }}
            <template v-if="p.LastVMID">– {{ p.LastVMID }}</template>
          </span>
        </div>
      </li>
    </ul>
  </section>
  <section v-else-if="tab === 'templates'">
    <div class="row">
      <h2>{{ t('Linux templates') }}</h2>
      <form class="inline" method="post" action="/admin/configuration">
        <ActionButton class="secondary" name="action" value="infra-ca">
          {{ t('Download guest CA') }}
        </ActionButton>
      </form>
    </div>
    <p>
      {{
        t('The native guest connects to the agent hostname on TCP 9443. Use the guest CA in the template.')
      }}
    </p>
    <RouterLink v-if="!providers.length" :to="link('providers')">{{ t('Add provider') }}</RouterLink>
    <ul>
      <li v-for="p in providers" :key="p.Name">
        <div class="row">
          <strong>
            {{ p.Name }} / {{ p.Kind === 'libvirt' ? p.Storage + '.raw' : p.TemplateID }} ({{ p.Arch }})
          </strong>
          <span>
            {{ t(p.Locked ? 'Locked' : p.Approved ? 'Approved' : p.Checked ? 'Verified' : 'Not checked') }}
          </span>
        </div>
        <div class="items">
          <span>Agent {{ p.AgentVersion }}</span>
          <span>Runner {{ p.RunnerVersion }}</span>
          <span v-if="p.TemplateGiB">{{ p.TemplateGiB }} GiB</span>
        </div>
        <TemplateManifest :item="p" :revision="data.Revision" />
        <details v-if="p.Permissions?.length">
          <summary>{{ t('Verified permissions') }} ({{ new Date(p.CheckedAt).toLocaleString() }})</summary>
          <ul>
            <li v-for="(right, i) in p.Permissions" :key="i" class="items">
              <code>{{ right.Privilege }}</code>
              <span>{{ right.Paths.join(' / ') }}</span>
            </li>
          </ul>
        </details>
        <small v-if="p.Digest">
          {{ t('Template digest') }}
          <code>{{ p.Digest }}</code>
        </small>
        <form v-if="!p.Locked" class="inline items" method="post" action="/admin/configuration">
          <input type="hidden" name="infra_revision" :value="data.Revision" />
          <input type="hidden" name="name" :value="p.Name" />
          <input type="hidden" name="version" :value="p.Revision" />
          <ActionButton class="secondary" name="action" value="infra-provider-check">
            {{ t('Check template') }}
          </ActionButton>
          <strong v-if="followers(p.Name).length">
            {{ t('Automatic update on approval') }} ({{ followers(p.Name).join(', ') }})
          </strong>
          <ActionButton
            v-if="
              p.Checked &&
              !p.Approved &&
              (!p.Manifest || (p.Trial?.State === 'deleted' && p.Trial.Result === 'Passed'))
            "
            name="action"
            value="infra-provider-approve"
            :data-confirm="
              t(
                followers(p.Name).length
                  ? 'Approve this template and start the scheduled rolling updates?'
                  : 'Approve this template digest and Linux manifest?',
              )
            "
            :data-confirm-subject="
              p.Manifest?.Trust ? p.Name + ' / ' + trustName(p.Manifest.Trust) : p.Name
            "
          >
            {{ t('Approve template') }}
          </ActionButton>
          <RouterLink v-if="p.Approved" :to="link('pools')">{{ t('Runner pools') }}</RouterLink>
        </form>
      </li>
    </ul>
  </section>
  <section v-else-if="tab === 'pools'">
    <div class="row">
      <h2>{{ t('Runner pools') }}</h2>
      <Button :disabled="!approved.length || !connected" aria-haspopup="dialog" @click="editing = ''">
        {{ t('Create pool') }}
      </Button>
    </div>
    <p v-if="!approved.length">
      <RouterLink :to="link('templates')">{{ t('Approve a template first') }}</RouterLink>
    </p>
    <p v-if="!connected">
      <RouterLink to="/admin/configuration?section=github">
        {{ t('Connect an organization first') }}
      </RouterLink>
    </p>
    <p>
      {{ t('Review the effective values and scaling mode before activation.') }}
    </p>
    <ul>
      <li v-for="(p, name) in data.Pools" :key="name">
        <div class="row">
          <strong>{{ name }} ({{ t('Revision') }} {{ data.Versions[name] }})</strong>
          <span>{{ t(p.Draining ? 'Draining' : p.Enabled ? 'Active' : 'Paused') }}</span>
        </div>
        <div class="items">
          <code>{{ p.Label }}</code>
          <span>{{ page.Groups?.[p.Installation] || p.RunnerGroupID }} ({{ p.Installation }})</span>
          <strong v-if="p.Alternatives?.length">{{ t('Dynamic placement') }}</strong>
          <span>{{ p.Connection.ID }} / {{ p.Node }} / {{ p.Storage }}</span>
          <span v-for="target in p.Alternatives" :key="target.Connection.ID">
            {{ target.Connection.ID }} / {{ target.Node }} / {{ target.Storage }}
            <template v-if="target.VMID">
              ({{ t('Template ID') }} {{ target.TemplateID }}, VMID {{ target.VMID }}–{{ target.VMIDEnd }})
            </template>
          </span>
          <span v-if="p.Kind === 'libvirt'">{{ p.Resources.Network }}</span>
          <span v-else>{{ p.Resources.Network }} (VLAN {{ p.VLAN }})</span>
        </div>
        <p class="items">
          <span>{{ p.Resources.CPUs }} vCPU</span>
          <span v-if="p.Resources.Sockets">
            {{ t('CPU sockets') }} {{ p.Resources.Sockets }} × {{ p.Resources.CPUs / p.Resources.Sockets }}
          </span>
          <span v-if="p.Resources.CPUModel">{{ t('Host CPU') }}</span>
          <span v-if="p.Resources.ReserveGiB">
            {{ t('Keep free on storage (GiB)') }} {{ p.Resources.ReserveGiB }}
          </span>
          <span v-if="p.Resources.RequireFirewall">{{ t('NIC firewall') }}</span>
          <span>{{ p.Resources.MemoryMiB }} MiB RAM</span>
          <span>{{ p.Resources.DiskGiB }} GiB</span>
          <span>{{ t('Clone timeout (seconds)') }} {{ p.CloneSeconds }}</span>
          <strong v-if="p.GuestTrust">{{ trustName(p.GuestTrust) }}</strong>
          <strong v-if="p.TemplateTest">{{ t('Template test without JIT') }}</strong>
          <span v-else-if="p.Automatic">{{ t('Priority') }} {{ p.Priority ?? 0 }}</span>
          <span>{{ t('Maximum instances') }} {{ p.MaxInstances }}</span>
        </p>
        <p v-if="p.Lifecycle" class="items">
          <strong>{{ t('VM lifecycle and time limits') }}</strong>
          <template v-for="[key, title] in lifecycleFields" :key="key">
            <span v-if="p.Lifecycle[key]">{{ t(title) }} {{ p.Lifecycle[key] }} s</span>
          </template>
        </p>
        <p v-if="p.Automatic" class="items">
          <strong>{{ t('Maximum allocation') }}</strong>
          <span>{{ p.Resources.CPUs * p.MaxInstances }} vCPU</span>
          <span>{{ p.Resources.MemoryMiB * p.MaxInstances }} MiB RAM</span>
          <span>{{ p.Resources.DiskGiB * p.MaxInstances }} GiB</span>
        </p>
        <template v-if="p.Kind === 'proxmox' || p.Kind === 'libvirt'">
          <small v-if="p.Kind === 'libvirt'">
            libvirt/KVM / SHA-256
            <code>{{ p.TemplateRevision }}</code>
          </small>
          <small v-else>
            {{ t('Template ID') }} {{ p.TemplateID }} → VMID {{ p.VMID }}
            <template v-if="p.Automatic">– {{ p.VMIDEnd ?? p.VMID }}</template>
            / {{ t('Template digest') }}
            <code>{{ p.TemplateRevision }}</code>
          </small>
          <small v-if="valid(p)" class="items">
            <span v-if="p.Kind !== 'libvirt'">
              {{ t('Verified permissions') }} ({{ data.Providers[p.Connection.ID]?.Permissions?.length }})
            </span>
            <span v-if="p.Automatic">
              {{ t('Automatic scaling') }} / {{ t('Parallel provisioning limit') }} {{ p.MaxCreating }} /
              {{ t('Prepared VMs in reserve') }} {{ p.MinReady }} / {{ p.IdleSeconds }} s
            </span>
            <span v-else>
              {{ t('One VM, one clone at a time, no warm instances. Linux without sudo or Docker.') }}
            </span>
          </small>
          <VMPoolUpdate
            v-if="data.Updates?.[name]"
            :update="data.Updates[name]!"
            :data="data"
            :name="name"
          />
          <p v-if="!valid(p)">{{ t('Check and approve the current provider and template first.') }}</p>
          <form class="inline items" method="post" action="/admin/configuration">
            <input type="hidden" name="infra_revision" :value="data.Revision" />
            <input type="hidden" name="name" :value="name" />
            <input type="hidden" name="version" :value="data.Versions[name]" />
            <Button
              v-if="p.Enabled && p.Automatic && !p.TemplateTest && !data.Updates?.[name]"
              type="button"
              class="secondary"
              :disabled="data.RestoreLocked"
              aria-haspopup="dialog"
              @click="editing = name"
            >
              {{ t('Plan rolling update') }}
            </Button>
            <EditButton
              v-if="
                !data.Updates?.[name] &&
                !p.Enabled &&
                !data.Instances?.some((v) => v.Pool === name && v.State !== 'deleted')
              "
              @click="editing = name"
            />
            <ActionButton
              v-if="!p.Enabled && valid(p) && instance(p)?.State !== 'deleted'"
              name="action"
              value="infra-activate"
              :disabled="data.RestoreLocked"
              :data-confirm="
                t(
                  p.TemplateTest
                    ? 'Create one test VM, check the guest and permanently delete it without registering a runner?'
                    : p.GuestTrust
                      ? 'Authorize automatic clones and JIT jobs with full control of each disposable guest?'
                      : p.Kind === 'libvirt'
                        ? 'Authorize automatic KVM clones, JIT registration and permanent disposal within these limits?'
                        : p.Automatic
                          ? 'Authorize automatic provisioning, JIT registration and permanent disposal of VMs in this range?'
                          : 'Activate this pool with the displayed routing and resources?',
                )
              "
              :data-confirm-subject="p.GuestTrust ? name + ' / ' + trustName(p.GuestTrust) : name"
            >
              {{ t('Activate') }}
            </ActionButton>
            <ActionButton
              v-if="p.Enabled || (p.Automatic && p.Draining)"
              class="secondary"
              name="action"
              value="infra-pause"
            >
              {{ t('Pause') }}
            </ActionButton>
            <ActionButton
              v-if="!p.Draining"
              class="secondary"
              name="action"
              value="infra-drain"
              :data-confirm="
                t(
                  p.Automatic
                    ? 'Drain this pool and permanently delete unused VMs after jobs finish?'
                    : 'Stop accepting new work and let the current job finish?',
                )
              "
              :data-confirm-subject="name"
            >
              {{ t('Drain') }}
            </ActionButton>
            <RouterLink v-if="p.Automatic" :to="link('instances')">{{ t('Instances') }}</RouterLink>
            <RouterLink v-else-if="instance(p)" :to="link('instances') + '#' + p.InstanceID">
              {{ t('View instance') }}
            </RouterLink>
          </form>
          <form
            v-if="p.Enabled && !p.Automatic && !instance(p)"
            method="post"
            action="/admin/configuration"
            class="inline items"
          >
            <input type="hidden" name="infra_revision" :value="data.Revision" />
            <input type="hidden" name="name" :value="name" />
            <input type="hidden" name="version" :value="data.Versions[name]" />
            <input type="hidden" name="instance" :value="p.InstanceID" />
            <input type="hidden" name="operation" value="clone" />
            <ActionButton
              name="action"
              value="infra-machine"
              :disabled="page.Paused || data.RestoreLocked"
              :data-confirm="t('Create a real full clone on Proxmox and allocate its disk?')"
              :data-confirm-subject="p.Node + ' / ' + p.VMID"
            >
              {{ t('Create test VM') }}
            </ActionButton>
            <small v-if="page.Paused">{{ t('Turn on scheduling to start a VM.') }}</small>
          </form>
        </template>
        <small v-else>{{ t('Simulation') }}</small>
      </li>
    </ul>
  </section>
  <section v-else>
    <div class="row">
      <h2>{{ t('Instances') }}</h2>
      <Button class="secondary" @click="$emit('refresh')">{{ t('Refresh') }}</Button>
    </div>
    <p v-if="!data.Instances?.length">{{ t('No VM instances yet.') }}</p>
    <ul>
      <li v-for="vm in data.Instances" :id="vm.ID" :key="vm.ID">
        <div class="row">
          <strong>{{ vm.Pool }} / {{ vm.Node }} / {{ vm.ExternalID }}</strong>
          <span>{{ t(vm.State) }} {{ vm.Consumed ? '(' + t('Consumed') + ')' : '' }}</span>
        </div>
        <div class="items">
          <code>{{ vm.ID }}</code>
          <span>{{ vm.Provider }}</span>
          <span>{{ t('Generation') }} {{ vm.Generation }}</span>
          <span v-if="vm.TemplateRevision">
            {{ t('Template revision') }}
            <code>{{ vm.TemplateRevision }}</code>
          </span>
          <span v-if="vm.PoolRevision">{{ t('Pool revision') }} {{ vm.PoolRevision }}</span>
          <span>{{ new Date(vm.Created).toLocaleString() }}</span>
          <span v-if="vm.AdmissionUntil && vm.AdmissionLimit">
            {{ t('Admission deadline') }} ({{ t(admissionReasons[vm.AdmissionLimit]) }})
            {{ new Date(vm.AdmissionUntil).toLocaleString() }}
          </span>
          <span v-if="vm.Seen">{{ t('Last seen') }} {{ new Date(vm.Seen).toLocaleString() }}</span>
        </div>
        <div v-if="timings(vm).length" class="items">
          <span v-for="[label, ms] in timings(vm)" :key="label">
            {{ t(label) }} {{ ms < 1000 ? ms + ' ms' : Math.round(ms / 100) / 10 + ' s' }}
          </span>
        </div>
        <div v-if="vm.TemplateTest || vm.TemplateResult" class="items">
          <strong>{{ t(vm.TemplateTest ? 'Template test without JIT' : 'Guest check') }}</strong>
          <span>
            {{ t(vm.TemplateResult || (vm.State === 'deleted' ? 'No guest report' : 'Waiting for guest')) }}
          </span>
          <span v-if="vm.TemplateCheckedAt">{{ new Date(vm.TemplateCheckedAt).toLocaleString() }}</span>
        </div>
        <div v-if="vm.CacheResult" class="items">
          <strong>{{ cacheDecision(vm) }}</strong>
          <span v-if="vm.CacheDecision !== 'mirror'">{{ t(vm.CacheResult) }}</span>
          <span>{{ t(vm.CacheMode === 'required' ? 'Required' : 'Preferred') }}</span>
          <span v-if="vm.CacheCheckedAt">
            {{ t('Last guest cache check') }} {{ new Date(vm.CacheCheckedAt).toLocaleString() }}
          </span>
        </div>
        <p v-if="vm.Task">{{ t('Task') }} {{ t(vm.Task) }}</p>
        <p v-if="vm.State === 'quarantined'">
          {{
            t(
              data.Pools[vm.Pool]?.Kind === 'simulation'
                ? 'Check the simulated inventory and instance identity.'
                : data.Pools[vm.Pool]?.Kind === 'libvirt'
                  ? 'Check the KVM domain, UUID and disk before recovery.'
                  : 'Check ownership and task history in Proxmox. Automatic retries are blocked.',
            )
          }}
        </p>
        <p v-if="vm.Progress">{{ t(vm.Progress) }}</p>
        <p v-if="vm.AccessPending">
          {{
            t(
              'Temporary guest access is not yet confirmed revoked. Registration and VM changes are blocked.',
            )
          }}
        </p>
        <p v-if="vm.Assignment" class="items">
          <RouterLink :to="{ path: '/admin/runner', query: { id: vm.Assignment } }">
            {{ vm.Assignment }}
          </RouterLink>
          <span>{{ t(vm.Phase) }}</span>
          <span>Runner {{ vm.Runner || '—' }}</span>
          <span>Job {{ vm.Job || '—' }}</span>
          <RouterLink
            v-if="vm.Consumed"
            :to="{ query: { section: 'infrastructure', tab: 'diagnostics', match: vm.Assignment } }"
          >
            {{ t('Runner diagnostics') }}
          </RouterLink>
        </p>
        <form v-if="actions(vm).length" class="inline items" method="post" action="/admin/configuration">
          <input type="hidden" name="action" value="infra-machine" />
          <input type="hidden" name="infra_revision" :value="data.Revision" />
          <input type="hidden" name="name" :value="vm.Pool" />
          <input type="hidden" name="version" :value="data.Versions[vm.Pool]" />
          <input type="hidden" name="instance" :value="vm.ID" />
          <ActionButton
            v-for="op in actions(vm)"
            :key="op"
            name="operation"
            :value="op"
            :class="{ secondary: ['delete', 'stop', 'force-stop'].includes(op) }"
            :data-confirm="ask(op)"
            :data-confirm-subject="vm.Node + ' / ' + vm.ExternalID"
          >
            {{ t(ops[op]) }}
          </ActionButton>
        </form>
      </li>
    </ul>
  </section>
  <SettingsDialog
    v-if="editing !== undefined && tab === 'providers'"
    :title="t(editing ? 'Edit provider' : 'Add provider')"
    :action="local ? 'infra-provider-libvirt' : 'infra-provider'"
    :submit-label="t('Save provider')"
    @close="editing = undefined"
  >
    <input type="hidden" name="infra_revision" :value="data.Revision" />
    <input type="hidden" name="version" :value="data.Providers[editing]?.Revision ?? 0" />
    <label v-if="!editing">
      {{ t('Provider type') }}
      <select v-model="driver">
        <option value="proxmox">Proxmox</option>
        <option value="libvirt" :disabled="!kvmAvailable">libvirt/KVM</option>
      </select>
    </label>
    <small v-if="!kvmAvailable && (!editing || local)">
      {{ t('Configure RUNRS_LIBVIRT_ROOT for local KVM or RUNRS_LIBVIRT_REMOTES for SSH targets.') }}
    </small>
    <LibvirtForm
      v-if="local"
      :available="data.LibvirtAvailable"
      :remotes="data.LibvirtRemotes"
      :item="data.Providers[editing]"
    />
    <VMProviderForm v-else :item="data.Providers[editing]" />
  </SettingsDialog>
  <SettingsDialog
    v-if="editing !== undefined && tab === 'pools'"
    :title="t(rolling ? 'Plan rolling update' : editing ? 'Edit pool' : 'Create pool')"
    :action="rolling ? 'infra-update-preview' : 'infra-preview'"
    :submit-label="t('Check and save preview')"
    @close="editing = undefined"
  >
    <input type="hidden" name="infra_revision" :value="data.Revision" />
    <input type="hidden" name="version" :value="data.Versions[editing] ?? 0" />
    <VMPoolForm
      :page="page"
      :providers="rolling ? providers.filter((p) => p.Checked && !p.Locked) : approved"
      :item="data.Pools[editing]"
      :name="editing"
    />
  </SettingsDialog>
</template>
