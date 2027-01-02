<script setup lang="ts">
import { computed, ref } from 'vue'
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
const choices = computed(() =>
  providers.filter((p) => !item || (item.Kind === 'libvirt') === (p.Kind === 'libvirt')),
)
const provider = computed(() => providers.find((p) => p.Name === selected.value))
const local = computed(() => provider.value?.Kind === 'libvirt')
const automatic = ref(item?.Automatic ?? false)
const slots = computed(() =>
  local.value ? 16 : provider.value?.LastVMID ? provider.value.LastVMID - provider.value.VMID + 1 : 1,
)
const label = ref(item?.Label ?? 'rr-vm-linux')
const conflict = computed(
  () =>
    Object.keys(page.Profiles ?? {}).some((p) => 'rr-' + p === label.value.toLowerCase()) ||
    Object.entries(page.Infrastructure?.Pools ?? {}).some(
      ([key, p]) => key !== name && p.Label.toLowerCase() === label.value.toLowerCase(),
    ),
)
</script>
<template>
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
    <span>{{ provider.Storage }}</span>
    <span v-if="local">{{ provider.Bridge }}</span>
    <span v-else>{{ provider.Bridge }} (VLAN {{ provider.VLAN }})</span>
  </div>
  <div class="grid">
    <label>
      {{ t('GitHub installation') }}
      <select name="installation" v-model="installation" required>
        <option v-for="i in installs" :key="i.id" :value="i.id">{{ i.organization }} ({{ i.id }})</option>
      </select>
    </label>
    <label>
      {{ t('Routing label') }}
      <input name="label" required v-model="label" maxlength="48" :pattern="local ? 'rr-vm-.+' : 'rr-.+'" />
    </label>
  </div>
  <p role="alert" v-if="conflict">{{ t('This label is already in use.') }}</p>
  <input type="hidden" name="group" :value="route?.runner_group_id" />
  <div v-if="route" class="items">
    <strong>{{ page.Groups?.[route.id] || route.runner_group_id }}</strong>
    <span v-for="repo in route.repositories" :key="repo.id">{{ repo.name }}</span>
  </div>
  <div class="grid">
    <label>
      {{ t('CPU cores') }}
      <input type="number" name="cores" min="1" max="256" required :value="item?.Resources.CPUs ?? 2" />
    </label>
    <label>
      {{ t('RAM (MiB)') }}
      <input
        type="number"
        name="memory"
        min="512"
        max="1048576"
        required
        :value="item?.Resources.MemoryMiB ?? 4096"
      />
    </label>
    <label>
      {{ t('System disk (GiB)') }}
      <input
        :key="selected"
        type="number"
        name="disk"
        :min="provider?.TemplateGiB ?? 1"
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
  <template v-if="local">
    <input type="hidden" name="automatic" value="yes" />
    <p>{{ t('Automatic scaling with a unique UUID for each VM. Use a dedicated rr-vm- label.') }}</p>
  </template>
  <label v-else class="items">
    <input type="checkbox" name="automatic" value="yes" v-model="automatic" />
    {{ t('Automatic scaling') }}
  </label>
  <template v-if="automatic || local">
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
    <small v-if="provider && !local">VMID {{ provider.VMID }} – {{ provider.VMID + slots - 1 }}</small>
  </template>
  <template v-else>
    <input type="hidden" name="max_instances" value="1" />
    <input type="hidden" name="max_creating" value="1" />
    <input type="hidden" name="min_ready" value="0" />
    <small>{{ t('One VM, one clone at a time, no warm instances. Linux without sudo or Docker.') }}</small>
  </template>
</template>
