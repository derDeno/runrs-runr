<script setup lang="ts">
import { lifecycleFields } from './lifecycle'
import { trustName } from './guestTrust'
import { computed, ref, watch } from 'vue'
import { t } from './store'
import type { Config, VMProvider, VMPool } from './api'
const { page, providers, item, name } = defineProps<{
  page: Config
  providers: VMProvider[]
  item?: VMPool
  name: string
}>()
const installs = computed(() =>
  (page.Apps ?? []).flatMap((app) => app.Installations ?? []).filter((i) => i.runner_group_id > 0),
)
const installation = ref(item?.Installation ?? installs.value[0]?.id)
const route = computed(() => installs.value.find((i) => i.id === installation.value))
const selected = ref(item?.Connection.ID ?? providers[0]?.Name)
const rolling = !!item?.Enabled
const choices = computed(() =>
  providers.filter((p) => {
    if (!item) return true
    if ((item.Kind === 'libvirt') !== (p.Kind === 'libvirt')) return false
    if (!rolling) return true
    const base = providers.find((q) => q.Name === item.Connection.ID)
    return (
      base &&
      p.Scope === base.Scope &&
      p.Node === base.Node &&
      p.Bridge === base.Bridge &&
      p.VLAN === base.VLAN &&
      p.Arch === base.Arch &&
      p.Endpoint === base.Endpoint &&
      p.TokenID === base.TokenID &&
      (p.Manifest?.Trust ?? '') === (item.GuestTrust ?? '') &&
      (!base.Manifest || !!p.Manifest) &&
      (item.Kind === 'libvirt' ||
        (((p.VMID === base.VMID && (p.LastVMID || p.VMID) === (base.LastVMID || base.VMID)) ||
          p.VMID > (base.LastVMID || base.VMID) ||
          base.VMID > (p.LastVMID || p.VMID)) &&
          p.Storage === base.Storage &&
          p.ResourcePool === base.ResourcePool))
    )
  }),
)
const provider = computed(() => providers.find((p) => p.Name === selected.value))
const local = computed(() => provider.value?.Kind === 'libvirt')
const testOnly = computed(() => !rolling && !!provider.value?.Manifest && !provider.value.Approved)
const automatic = ref(item?.Automatic ?? false)
const extra = ref(item?.Alternatives?.map((p) => p.Connection.ID) ?? [])
watch(selected, () => {
  if (!rolling) extra.value = []
})
const compatible = computed(() =>
  choices.value.filter((p) => {
    const base = provider.value
    return (
      base &&
      p.Name !== base.Name &&
      p.Approved &&
      p.Kind === base.Kind &&
      p.Arch === base.Arch &&
      p.AgentVersion === base.AgentVersion &&
      p.RunnerVersion === base.RunnerVersion &&
      p.Bridge === base.Bridge &&
      p.VLAN === base.VLAN &&
      JSON.stringify(p.Manifest) === JSON.stringify(base.Manifest) &&
      (p.Scope !== base.Scope ||
        (!local.value &&
          (p.Node !== base.Node || p.Storage !== base.Storage) &&
          (p.VMID > (base.LastVMID || base.VMID) || base.VMID > (p.LastVMID || p.VMID))))
    )
  }),
)
const primarySlots = computed(() =>
  local.value ? 16 : provider.value?.LastVMID ? provider.value.LastVMID - provider.value.VMID + 1 : 1,
)
const slots = computed(() =>
  Math.min(
    16,
    primarySlots.value +
      (rolling ? providers : compatible.value)
        .filter((p) => extra.value.includes(p.Name))
        .reduce((n, p) => n + (p.LastVMID || p.VMID) - p.VMID + 1, 0),
  ),
)
const trust = computed(() => provider.value?.Manifest?.Trust ?? '')
const prefix = computed(() => (trust.value ? 'rr-vm-' + trust.value + '-' : 'rr-vm-'))
const label = ref(item?.Label ?? prefix.value + 'linux')
watch(prefix, (next, old) => {
  if (label.value === old + 'linux') label.value = next + 'linux'
})
const conflict = computed(
  () =>
    Object.keys(page.Profiles ?? {}).some((p) => 'rr-' + p === label.value.toLowerCase()) ||
    Object.entries(page.Infrastructure?.Pools ?? {}).some(
      ([key, p]) => key !== name && p.Label.toLowerCase() === label.value.toLowerCase(),
    ),
)
</script>
<template>
  <p v-if="rolling">
    {{
      t(
        'The active pool stays unchanged until confirmation. Routing, trust and target locations stay fixed.',
      )
    }}
  </p>
  <input v-if="rolling && extra.length" type="hidden" name="extra_providers" :value="extra.join(',')" />
  <div class="grid">
    <label>
      {{ t('Name') }}
      <input
        autofocus
        name="name"
        required
        :maxlength="local ? 41 : 45"
        :pattern="local ? '[a-z][a-z0-9\\-]*' : undefined"
        :value="name"
        :readonly="!!name"
        placeholder="linux-medium"
      />
    </label>
    <label>
      {{ t('Provider') }}
      <select name="provider" v-model="selected" required>
        <option v-for="p in choices" :key="p.Name" :value="p.Name">{{ p.Name }} ({{ p.Node }})</option>
      </select>
    </label>
  </div>
  <div v-if="provider" class="items">
    <strong v-if="local">libvirt/KVM</strong>
    <strong v-else>{{ t('Template ID') }} {{ provider.TemplateID }}</strong>
    <span>Linux {{ provider.Arch }}</span>
    <strong>{{ trustName(trust) }}</strong>
    <span v-if="provider.Manifest?.Timezone">{{ provider.Manifest.Timezone }}</span>
    <span>{{ provider.Storage }}</span>
    <span v-if="local">{{ provider.Bridge }}</span>
    <span v-else>{{ provider.Bridge }} (VLAN {{ provider.VLAN }})</span>
  </div>
  <div class="grid">
    <label>
      {{ t('GitHub installation') }}
      <input v-if="rolling" type="hidden" name="installation" :value="installation" />
      <select name="installation" :disabled="rolling" v-model="installation" required>
        <option v-for="i in installs" :key="i.id" :value="i.id">{{ i.organization }} ({{ i.id }})</option>
      </select>
    </label>
    <label>
      {{ t('Routing label') }}
      <input
        name="label"
        required
        v-model="label"
        :readonly="rolling"
        maxlength="48"
        :pattern="trust ? prefix + '.+' : local ? 'rr-vm-.+' : 'rr-.+'"
      />
    </label>
  </div>
  <small v-if="trust">
    {{ t('Required label prefix') }}
    <code>{{ prefix }}</code>
  </small>
  <p role="alert" v-if="conflict">{{ t('This label is already in use.') }}</p>
  <input type="hidden" name="group" :value="route?.runner_group_id" />
  <div v-if="route" class="items">
    <strong>{{ page.Groups?.[route.id] || route.runner_group_id }}</strong>
    <span v-for="repo in route.repositories" :key="repo.id">{{ repo.name }}</span>
  </div>
  <label
    class="items"
    v-if="trust && route?.repositories?.length"
    :key="[selected, installation, trust, route?.repositories?.map((r) => r.id)].join('/')"
  >
    <input type="checkbox" required name="guest_rights" :value="trust" />
    {{ t('I trust every repository in this group with full control of a disposable guest.') }} ({{
      trustName(trust)
    }})
  </label>
  <p v-else-if="trust" role="alert">{{ t('Select a runner group with trusted private repositories.') }}</p>
  <div class="grid">
    <label>
      {{ t('Total vCPUs') }}
      <input
        type="number"
        name="cores"
        :min="provider?.Manifest?.CPUs ?? 1"
        max="256"
        required
        :value="Math.max(provider?.Manifest?.CPUs ?? 1, item?.Resources.CPUs ?? 2)"
      />
    </label>
    <label>
      {{ t('RAM (MiB)') }}
      <input
        type="number"
        name="memory"
        :min="provider?.Manifest?.MemoryMiB ?? 512"
        max="1048576"
        required
        :value="Math.max(provider?.Manifest?.MemoryMiB ?? 512, item?.Resources.MemoryMiB ?? 4096)"
      />
    </label>
    <label>
      {{ t('System disk (GiB)') }}
      <input
        :key="selected"
        type="number"
        name="disk"
        :min="Math.max(provider?.Manifest?.DiskGiB ?? 1, provider?.TemplateGiB ?? 1)"
        :max="provider?.DiskGiB"
        required
        :value="selected === item?.Connection.ID ? item?.Resources.DiskGiB : provider?.DiskGiB"
      />
    </label>
    <label>
      {{ t('Clone timeout (seconds)') }}
      <input
        type="number"
        min="1"
        max="3600"
        name="clone_seconds"
        required
        :value="item?.CloneSeconds ?? 900"
      />
    </label>
  </div>
  <details>
    <summary>{{ t('Advanced hardware') }}</summary>
    <div class="grid">
      <label>
        {{ t('CPU sockets') }}
        <select name="sockets" :value="item?.Resources.Sockets ?? ''">
          <option value="">{{ t('Provider default') }}</option>
          <option v-for="n in [1, 2, 4]" :key="n">{{ n }}</option>
        </select>
      </label>
      <label>
        {{ t('CPU model') }}
        <select name="cpu_model" :value="item?.Resources.CPUModel ?? ''">
          <option value="">{{ t('Provider default') }}</option>
          <option value="host">{{ t('Host CPU') }}</option>
        </select>
      </label>
      <label>
        {{ t('Keep free on storage (GiB)') }}
        <input
          type="number"
          min="0"
          max="65536"
          name="reserve_gib"
          :value="item?.Resources.ReserveGiB ?? 0"
        />
      </label>
    </div>
    <small>
      {{ t('Total vCPUs must divide evenly across sockets. Host CPU mode can restrict migration.') }}
    </small>
    <label v-if="!local">
      <input
        type="checkbox"
        name="require_firewall"
        value="yes"
        :checked="item?.Resources.RequireFirewall"
      />
      {{ t('Require the NIC firewall flag on template and clone') }}
    </label>
  </details>
  <template v-if="testOnly">
    <input type="hidden" name="template_test" value="yes" />
    <input type="hidden" name="automatic" value="yes" />
    <input type="hidden" name="max_instances" value="1" />
    <input type="hidden" name="max_creating" value="1" />
    <input type="hidden" name="min_ready" value="0" />
    <input type="hidden" name="idle_seconds" value="30" />
    <strong>{{ t('Template test without JIT') }}</strong>
    <p>{{ t('One activation checks one VM. After approval, pause and edit this pool to accept jobs.') }}</p>
  </template>
  <template v-else-if="local || trust || rolling">
    <input type="hidden" name="automatic" value="yes" />
    <p v-if="local">
      {{ t('Automatic scaling with a unique UUID for each VM. Use a dedicated rr-vm- label.') }}
    </p>
  </template>
  <label v-else class="items">
    <input type="checkbox" name="automatic" value="yes" v-model="automatic" />
    {{ t('Automatic scaling') }}
  </label>
  <template v-if="!testOnly && (automatic || local || trust)">
    <fieldset v-if="!rolling && (compatible.length || extra.length)">
      <legend>{{ t('Dynamic placement') }}</legend>
      <p>
        {{
          t(
            'Choose up to seven additional targets. Placement considers CPU, memory and existing bookings. Nodes in maintenance receive no new work.',
          )
        }}
      </p>
      <input v-if="extra.length" type="hidden" name="extra_providers" :value="extra.join(',')" />
      <label class="items" v-for="p in compatible" :key="p.Name">
        <input
          type="checkbox"
          v-model="extra"
          :value="p.Name"
          :disabled="extra.length >= 7 && !extra.includes(p.Name)"
        />
        {{ p.Name }} / {{ p.Node }} / {{ p.Storage }}
        <span v-if="!local">
          {{ t('Template ID') }} {{ p.TemplateID }}, VMID {{ p.VMID }}–{{ p.LastVMID || p.VMID }}
        </span>
      </label>
      <label
        class="items"
        v-for="id in extra.filter((id) => !compatible.some((p) => p.Name === id))"
        :key="id"
      >
        <input type="checkbox" v-model="extra" :value="id" />
        {{ id }} ({{ t('Unavailable') }})
      </label>
    </fieldset>
    <label>
      {{ t('Priority (0–100, highest first)') }}
      <input type="number" name="priority" min="0" max="100" required :value="item?.Priority ?? 0" />
    </label>
    <p>
      {{
        t(
          'Activation authorizes automatic full clones, guest sessions, shutdown and permanent deletion within the displayed limits.',
        )
      }}
    </p>
    <div class="grid" :key="selected">
      <label>
        {{ t('Maximum instances') }}
        <input
          type="number"
          name="max_instances"
          min="1"
          :max="slots"
          required
          :value="Math.min(slots, item?.MaxInstances ?? 1)"
        />
      </label>
      <label>
        {{ t('Parallel provisioning limit') }}
        <input
          type="number"
          name="max_creating"
          min="1"
          :max="slots"
          required
          :value="Math.min(slots, item?.MaxCreating ?? 1)"
        />
      </label>
      <label>
        {{ t('Prepared VMs in reserve') }}
        <input type="number" name="min_ready" min="0" :max="slots" required :value="item?.MinReady ?? 0" />
      </label>
      <label>
        {{ t('Idle timeout (seconds)') }}
        <input
          type="number"
          name="idle_seconds"
          min="30"
          max="86400"
          required
          :value="item?.IdleSeconds || 300"
        />
      </label>
    </div>
    <details :open="!!item?.Lifecycle">
      <summary>{{ t('VM lifecycle and time limits') }}</summary>
      <p>
        {{
          t(
            'Enter seconds or leave blank for the default. Expired VMs are replaced as needed. Only the job runtime limit stops an active job.',
          )
        }}
      </p>
      <div class="grid">
        <label v-for="[key, title, min, max] in lifecycleFields" :key="key">
          {{ t(title) }} ({{ min }}–{{ max }} s)
          <input
            type="number"
            :name="key.toLowerCase() + '_seconds'"
            :min="min"
            :max="max"
            :value="item?.Lifecycle?.[key] || ''"
            :placeholder="t('Default')"
          />
        </label>
      </div>
      <small>
        {{ t('Reserve age cannot exceed VM age. Existing session and identity limits still apply.') }}
      </small>
    </details>
    <small v-if="provider && !local">
      VMID {{ provider.VMID }} – {{ provider.VMID + primarySlots - 1 }}
    </small>
  </template>
  <template v-else-if="!testOnly">
    <input type="hidden" name="max_instances" value="1" />
    <input type="hidden" name="max_creating" value="1" />
    <input type="hidden" name="min_ready" value="0" />
    <small>{{ t('One VM, one clone at a time, no warm instances. Linux without sudo or Docker.') }}</small>
  </template>
</template>
