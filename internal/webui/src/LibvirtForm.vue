<script setup lang="ts">
import ProviderInventory from './ProviderInventory.vue'
import { reactive, watch, ref } from 'vue'
import type { VMProvider } from './api'
import { t } from './store'
const props = defineProps<{ item?: VMProvider; available?: boolean; remotes?: Record<string, string> }>()
const names = Object.keys(props.remotes ?? {}).sort()
const target = ref(props.item ? (props.item.Remote ?? '') : props.available ? '' : (names[0] ?? ''))
const node = ref(props.item?.Node ?? props.remotes?.[target.value])
watch(target, () => {
  node.value = props.remotes?.[target.value]
  placement.Digest = ''
  placement.Bridge = ''
  placement.Storage = ''
})
const placement = reactive({
  Name: props.item?.Name,
  AgentVersion: props.item?.AgentVersion,
  RunnerVersion: props.item?.RunnerVersion,
  Bridge: props.item?.Bridge,
  Storage: props.item?.Storage,
  DiskGiB: props.item?.DiskGiB ?? 40,
  Digest: props.item?.Digest,
})
</script>
<template>
  <p>
    {{ t('The selected Linux x64 host checks the RAW image in its approved templates directory.') }}
  </p>
  <div class="grid">
    <label>
      {{ t('Name') }}
      <input
        name="name"
        required
        maxlength="48"
        v-model="placement.Name"
        :readonly="!!item"
        placeholder="kvm-lab"
      />
    </label>
    <label>
      {{ t('KVM host') }}
      <select v-if="!item" v-model="target" name="remote">
        <option v-if="available" value="">{{ t('Local host') }}</option>
        <option v-for="name in names" :key="name" :value="name">SSH / {{ name }}</option>
      </select>
      <template v-else>
        <input readonly :value="target ? 'SSH / ' + target : t('Local host')" />
        <input type="hidden" name="remote" :value="target" />
      </template>
    </label>
  </div>
  <ProviderInventory
    :key="target"
    kvm
    :item="item"
    @apply="
      (p) => {
        node = p.Node
        placement.Bridge = p.Bridge
        if (placement.Storage !== p.Template) placement.Digest = ''
        placement.Storage = p.Template
        placement.DiskGiB = Math.max(placement.DiskGiB, p.DiskGiB)
      }
    "
  />
  <div class="grid">
    <label>
      {{ t('Host name reported by virsh') }}
      <input name="node" required :key="target" :readonly="!!target" v-model="node" placeholder="kvm01" />
    </label>
    <label>
      {{ t('Active libvirt network') }}
      <input name="bridge" required v-model="placement.Bridge" placeholder="rr-isolated" />
    </label>
    <label>
      {{ t('RAW template name without extension') }}
      <input name="template" required maxlength="48" v-model="placement.Storage" placeholder="linux" />
    </label>
    <label>
      {{ t('Maximum disk size (GiB)') }}
      <input name="disk_limit" type="number" min="1" max="65536" required v-model="placement.DiskGiB" />
    </label>
  </div>
  <label>
    {{ t('Expected SHA-256 of the RAW image') }}
    <input name="sha256" pattern="[a-fA-F0-9]{64}" required v-model="placement.Digest" />
  </label>
  <div class="grid">
    <label>
      {{ t('Agent version') }}
      <input name="agent_version" required v-model="placement.AgentVersion" />
    </label>
    <label>
      {{ t('Actions Runner version') }}
      <input name="runner_version" required v-model="placement.RunnerVersion" />
    </label>
  </div>
</template>
