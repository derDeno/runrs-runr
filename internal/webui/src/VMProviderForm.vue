<script setup lang="ts">
import type { VMProvider } from './api'
import { t } from './store'
defineProps<{ item?: VMProvider }>()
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
        :value="item?.Name"
        :readonly="!!item"
        placeholder="pve-lab"
      />
    </label>
    <label>
      {{ t('Cluster ID') }}
      <input name="scope" required :value="item?.Scope" :readonly="!!item" placeholder="lab" />
    </label>
    <label>
      {{ t('Proxmox HTTPS address') }}
      <input
        name="endpoint"
        type="url"
        required
        :value="item?.Endpoint"
        placeholder="https://pve.example.org:8006"
      />
    </label>
    <label>
      {{ t('Tested PVE version') }}
      <input name="pve_version" required :value="item?.Version" placeholder="9.1.1" />
    </label>
    <label>
      {{ t('Token ID') }}
      <input name="token_id" required :value="item?.TokenID" placeholder="runner@pve!pilot" />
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
          :value="item?.ACLTokenID"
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
  <strong>{{ t('Allowed placement') }}</strong>
  <div class="grid">
    <label>
      {{ t('Node') }}
      <input name="node" required :value="item?.Node" placeholder="pve01" />
    </label>
    <label>
      {{ t('Resource pool') }}
      <input name="resource_pool" required :value="item?.ResourcePool" placeholder="pilot" />
    </label>
    <label>
      {{ t('Storage') }}
      <input name="storage" required :value="item?.Storage" placeholder="local-lvm" />
    </label>
    <label>
      {{ t('Disk limit (GiB)') }}
      <input type="number" name="disk_limit" min="1" max="65536" required :value="item?.DiskGiB ?? 32" />
    </label>
    <label>
      {{ t('Bridge') }}
      <input name="bridge" required :value="item?.Bridge" placeholder="vmbr1" />
    </label>
    <label>
      {{ t('VLAN (0 for untagged)') }}
      <input type="number" name="vlan" min="0" max="4094" required :value="item?.VLAN ?? 0" />
    </label>
    <label>
      {{ t('Template ID') }}
      <input
        name="template_id"
        type="number"
        min="100"
        max="999999999"
        required
        :value="item?.TemplateID"
      />
    </label>
    <label>
      {{ t('Target VMID') }}
      <input name="vmid" type="number" min="100" max="999999999" required :value="item?.VMID" />
    </label>
    <label>
      {{ t('Last permitted VMID (optional, up to 16 IDs)') }}
      <input name="last_vmid" type="number" min="100" max="999999999" :value="item?.LastVMID || ''" />
    </label>
  </div>
  <strong>{{ t('Linux template manifest') }}</strong>
  <div class="grid">
    <label>
      {{ t('Architecture') }}
      <select name="arch" :value="item?.Arch ?? 'amd64'">
        <option>amd64</option>
        <option>arm64</option>
      </select>
    </label>
    <label>
      {{ t('Agent version') }}
      <input name="agent_version" required :value="item?.AgentVersion" />
    </label>
    <label>
      {{ t('Actions Runner version') }}
      <input name="runner_version" required :value="item?.RunnerVersion" placeholder="2.339.1" />
    </label>
  </div>
  <small>{{ t('Saving requires a new check and template approval. No VM will be created.') }}</small>
</template>
