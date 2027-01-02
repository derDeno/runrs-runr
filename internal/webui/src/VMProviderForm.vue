<script setup lang="ts">
import ProviderInventory from './ProviderInventory.vue'
import { reactive } from 'vue'
import type { VMProvider } from './api'
import { t } from './store'
const props = defineProps<{ item?: VMProvider }>()
const placement = reactive({
  Name: props.item?.Name,
  Scope: props.item?.Scope,
  Endpoint: props.item?.Endpoint,
  TokenID: props.item?.TokenID,
  ACLTokenID: props.item?.ACLTokenID,
  LastVMID: props.item?.LastVMID || '',
  Arch: props.item?.Arch ?? 'amd64',
  AgentVersion: props.item?.AgentVersion,
  RunnerVersion: props.item?.RunnerVersion,
  Node: props.item?.Node,
  Bridge: props.item?.Bridge,
  Storage: props.item?.Storage,
  DiskGiB: props.item?.DiskGiB ?? 32,
  VLAN: props.item?.VLAN ?? 0,
  TemplateID: props.item?.TemplateID,
  ResourcePool: props.item?.ResourcePool,
  VMID: props.item?.VMID,
  Version: props.item?.Version,
})
</script>
<template>
  <div class="grid">
    <label>
      {{ t('Name') }}
      <input
        autofocus
        name="name"
        required
        maxlength="48"
        v-model="placement.Name"
        :readonly="!!item"
        placeholder="pve-lab"
      />
    </label>
    <label>
      {{ t('Cluster ID') }}
      <input name="scope" required v-model="placement.Scope" :readonly="!!item" placeholder="lab" />
    </label>
    <label>
      {{ t('Proxmox HTTPS address') }}
      <input
        name="endpoint"
        type="url"
        required
        v-model="placement.Endpoint"
        placeholder="https://pve.example.org:8006"
      />
    </label>
    <label>
      {{ t('Tested PVE version') }}
      <input name="pve_version" required v-model="placement.Version" placeholder="9.1.1" />
    </label>
    <label>
      {{ t('Token ID') }}
      <input name="token_id" required v-model="placement.TokenID" placeholder="runner@pve!pilot" />
    </label>
    <label>
      {{ t('Token secret') }}
      <input
        name="token"
        autocomplete="new-password"
        type="password"
        :required="!item"
        :placeholder="item ? t('Keep stored token') : ''"
      />
    </label>
  </div>
  <details :open="!!item?.ACLTokenID">
    <summary>{{ t('Automatic guest file access') }}</summary>
    <p>
      {{
        t(
          'Optional. Use a separate ACL token restricted to the approved VM paths. The RunrsGuestRead role must contain only VM.GuestAgent.FileRead.',
        )
      }}
    </p>
    <div class="grid">
      <label>
        {{ t('ACL token ID') }}
        <input
          name="acl_token_id"
          autocomplete="off"
          v-model="placement.ACLTokenID"
          placeholder="acl@pve!bootstrap"
        />
      </label>
      <label>
        {{ t('ACL token secret') }}
        <input
          name="acl_token"
          type="password"
          autocomplete="new-password"
          :placeholder="item?.ACLTokenID ? t('Keep stored token') : ''"
        />
      </label>
    </div>
    <small v-if="item?.ACLTokenID">
      {{ t('Clear the ACL token ID to return to manual permissions.') }}
    </small>
  </details>
  <details>
    <summary>{{ t('Certificate authority') }}</summary>
    <label>
      {{ t('Trusted CA certificates (PEM)') }}
      <textarea
        name="ca"
        rows="3"
        :placeholder="item?.CustomCA ? t('Keep stored CA') : t('System trust store')"
      />
    </label>
    <label v-if="item?.CustomCA">
      <input type="checkbox" name="system_ca" value="yes" />
      {{ t('Use system trust store') }}
    </label>
  </details>
  <ProviderInventory
    :item="item"
    @apply="
      (p, pool, vmid) => {
        placement.Node = p.Node
        placement.Storage = p.Storage
        placement.Bridge = p.Bridge
        placement.VLAN = p.VLAN
        placement.TemplateID = p.TemplateID
        placement.DiskGiB = Math.max(placement.DiskGiB, p.DiskGiB)
        if (pool) placement.ResourcePool = pool
        if (!placement.VMID) placement.VMID = vmid
      }
    "
  />
  <strong>{{ t('Allowed placement') }}</strong>
  <div class="grid">
    <label>
      {{ t('Node') }}
      <input name="node" required v-model="placement.Node" placeholder="pve01" />
    </label>
    <label>
      {{ t('Resource pool') }}
      <input name="resource_pool" required v-model="placement.ResourcePool" placeholder="pilot" />
    </label>
    <label>
      {{ t('Storage') }}
      <input name="storage" required v-model="placement.Storage" placeholder="local-lvm" />
    </label>
    <label>
      {{ t('Disk limit (GiB)') }}
      <input type="number" name="disk_limit" min="1" max="65536" required v-model="placement.DiskGiB" />
    </label>
    <label>
      {{ t('Bridge') }}
      <input name="bridge" required v-model="placement.Bridge" placeholder="vmbr1" />
    </label>
    <label>
      {{ t('VLAN (0 for untagged)') }}
      <input type="number" name="vlan" min="0" max="4094" required v-model="placement.VLAN" />
    </label>
    <label>
      {{ t('Template ID') }}
      <input
        name="template_id"
        type="number"
        min="100"
        max="999999999"
        required
        v-model="placement.TemplateID"
      />
    </label>
    <label>
      {{ t('Target VMID') }}
      <input name="vmid" type="number" min="100" max="999999999" required v-model="placement.VMID" />
    </label>
    <label>
      {{ t('Last permitted VMID (optional, up to 16 IDs)') }}
      <input name="last_vmid" type="number" min="100" max="999999999" v-model="placement.LastVMID" />
    </label>
  </div>
  <strong>{{ t('Linux template manifest') }}</strong>
  <div class="grid">
    <label>
      {{ t('Architecture') }}
      <select name="arch" v-model="placement.Arch">
        <option>amd64</option>
        <option>arm64</option>
      </select>
    </label>
    <label>
      {{ t('Agent version') }}
      <input name="agent_version" required v-model="placement.AgentVersion" />
    </label>
    <label>
      {{ t('Actions Runner version') }}
      <input name="runner_version" required v-model="placement.RunnerVersion" placeholder="2.339.1" />
    </label>
  </div>
  <small>{{ t('Saving requires a new check and template approval. No VM will be created.') }}</small>
</template>
