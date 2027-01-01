<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import Button from 'primevue/button'
import SettingsDialog from './SettingsDialog.vue'
import ActionButton from './ActionButton.vue'
import EditButton from './EditButton.vue'
import VMProviderForm from './VMProviderForm.vue'
import VMPoolForm from './VMPoolForm.vue'
import { t } from './store'
import type { Config, Infrastructure, VMInstance, VMPool } from './api'
const { page, data } = defineProps<{ page: Config; data: Infrastructure }>()
defineEmits<{ refresh: [] }>()
const tabs = {
  providers: 'Providers',
  templates: 'Templates',
  pools: 'Runner pools',
  instances: 'Instances',
}
const route = useRoute()
const tab = computed(() => String(route.query.tab || 'providers'))
const link = (tab: string) => '/admin/configuration?section=infrastructure&tab=' + tab
const providers = computed(() => Object.values(data.Providers))
const approved = computed(() => providers.value.filter((p) => p.Approved && !p.Locked))
const connected = computed(() =>
  page.Apps?.some((a) => a.Installations?.some((i) => i.runner_group_id > 0)),
)
const editing = ref<string>()
const instance = (pool: VMPool) => data.Instances?.find((i) => i.ID === pool.InstanceID)
const valid = (pool: VMPool) =>
  approved.value.some((p) => p.Name === pool.Connection.ID && p.Revision === pool.ProviderRevision)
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
    ['Guest connected', 'Waiting for guest', 'Remove guest file access'].includes(vm.Progress)
  if (session) return ['cancel']
  if (vm.AccessPending) return []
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
function timings(vm: VMInstance) {
  return Object.entries({
    'Clone duration': vm.CloneMS,
    'Start duration': vm.StartMS,
    'JIT registration': vm.JITMS,
    'Deletion duration': vm.DeleteMS,
    'Open task age': vm.PendingMS,
  }).filter((entry): entry is [string, number] => entry[1] != null && entry[1] >= 0)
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
  <section v-if="tab === 'providers'">
    <div class="row">
      <h2>{{ t('Proxmox connections') }}</h2>
      <Button aria-haspopup="dialog" @click="editing = ''">{{ t('Add provider') }}</Button>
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
          <span>{{ t(p.ACLTokenID ? 'Automatic guest file access' : 'Manual guest file access') }}</span>
          <span>{{ p.ResourcePool }}</span>
          <span>{{ p.Storage }}</span>
          <span>{{ p.Bridge }} (VLAN {{ p.VLAN }})</span>
          <span>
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
          <strong>{{ p.Name }} / {{ p.TemplateID }} ({{ p.Arch }})</strong>
          <span>
            {{ t(p.Locked ? 'Locked' : p.Approved ? 'Approved' : p.Checked ? 'Verified' : 'Not checked') }}
          </span>
        </div>
        <div class="items">
          <span>Agent {{ p.AgentVersion }}</span>
          <span>Runner {{ p.RunnerVersion }}</span>
          <span v-if="p.TemplateGiB">{{ p.TemplateGiB }} GiB</span>
        </div>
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
          <ActionButton
            v-if="p.Checked && !p.Approved"
            name="action"
            value="infra-provider-approve"
            :data-confirm="t('Approve this template digest and Linux manifest?')"
            :data-confirm-subject="p.Name"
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
          <span>{{ p.Connection.ID }} / {{ p.Node }}</span>
          <span>{{ p.Storage }}</span>
          <span>{{ p.Resources.Network }} (VLAN {{ p.VLAN }})</span>
        </div>
        <p class="items">
          <span>{{ p.Resources.CPUs }} vCPU</span>
          <span>{{ p.Resources.MemoryMiB }} MiB RAM</span>
          <span>{{ p.Resources.DiskGiB }} GiB</span>
          <span>{{ p.CloneSeconds }} s</span>
          <span>{{ t('Maximum instances') }} {{ p.MaxInstances }}</span>
        </p>
        <p v-if="p.Automatic" class="items">
          <strong>{{ t('Maximum allocation') }}</strong>
          <span>{{ p.Resources.CPUs * p.MaxInstances }} vCPU</span>
          <span>{{ p.Resources.MemoryMiB * p.MaxInstances }} MiB RAM</span>
          <span>{{ p.Resources.DiskGiB * p.MaxInstances }} GiB</span>
        </p>
        <template v-if="p.Kind === 'proxmox'">
          <small>
            {{ t('Template ID') }} {{ p.TemplateID }} → VMID {{ p.VMID }}
            <template v-if="p.Automatic">– {{ p.VMIDEnd ?? p.VMID }}</template>
            / {{ t('Template digest') }}
            <code>{{ p.TemplateRevision }}</code>
          </small>
          <small v-if="valid(p)" class="items">
            <span>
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
          <p v-if="!valid(p)">{{ t('Check and approve the current provider and template first.') }}</p>
          <form class="inline items" method="post" action="/admin/configuration">
            <input type="hidden" name="infra_revision" :value="data.Revision" />
            <input type="hidden" name="name" :value="name" />
            <input type="hidden" name="version" :value="data.Versions[name]" />
            <EditButton
              v-if="!p.Enabled && !data.Instances?.some((v) => v.Pool === name && v.State !== 'deleted')"
              @click="editing = name"
            />
            <ActionButton
              v-if="!p.Enabled && valid(p) && instance(p)?.State !== 'deleted'"
              name="action"
              value="infra-activate"
              :disabled="data.RestoreLocked"
              :data-confirm="
                t(
                  p.Automatic
                    ? 'Authorize automatic provisioning, JIT registration and permanent disposal of VMs in this range?'
                    : 'Activate this pool with the displayed routing and resources?',
                )
              "
              :data-confirm-subject="name"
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
          <span>{{ new Date(vm.Created).toLocaleString() }}</span>
          <span v-if="vm.Seen">{{ t('Last seen') }} {{ new Date(vm.Seen).toLocaleString() }}</span>
        </div>
        <div v-if="timings(vm).length" class="items">
          <span v-for="[label, ms] in timings(vm)" :key="label">
            {{ t(label) }} {{ ms < 1000 ? ms + ' ms' : Math.round(ms / 100) / 10 + ' s' }}
          </span>
        </div>
        <p v-if="vm.Task">{{ t('Task') }} {{ t(vm.Task) }}</p>
        <p v-if="vm.State === 'quarantined'">
          {{
            t(
              data.Pools[vm.Pool]?.Kind === 'simulation'
                ? 'Check the simulated inventory and instance identity.'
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
    action="infra-provider"
    :submit-label="t('Save provider')"
    @close="editing = undefined"
  >
    <input type="hidden" name="infra_revision" :value="data.Revision" />
    <input type="hidden" name="version" :value="data.Providers[editing]?.Revision ?? 0" />
    <VMProviderForm :item="data.Providers[editing]" />
  </SettingsDialog>
  <SettingsDialog
    v-if="editing !== undefined && tab === 'pools'"
    :title="t(editing ? 'Edit pool' : 'Create pool')"
    action="infra-preview"
    :submit-label="t('Check and save preview')"
    @close="editing = undefined"
  >
    <input type="hidden" name="infra_revision" :value="data.Revision" />
    <input type="hidden" name="version" :value="data.Versions[editing] ?? 0" />
    <VMPoolForm :page="page" :providers="approved" :item="data.Pools[editing]" :name="editing" />
  </SettingsDialog>
</template>
