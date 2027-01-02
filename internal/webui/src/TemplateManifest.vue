<script setup lang="ts">
import { guestClasses, trustName } from './guestTrust'
import { ref } from 'vue'
import Button from 'primevue/button'
import SettingsDialog from './SettingsDialog.vue'
import { t } from './store'
import type { VMProvider } from './api'
const { item, revision } = defineProps<{ item: VMProvider; revision: number }>()
const editing = ref(false)
const network = ref(false)
const trust = ref(item.Manifest?.Trust ?? '')
function editManifest() {
  trust.value = item.Manifest?.Trust ?? ''
  network.value = item.Manifest?.Checks?.Network ?? false
  editing.value = true
}
const tools = { Git: 'git', Curl: 'curl', JQ: 'jq', Tar: 'tar', Unzip: 'unzip', Node: 'nodejs' } as const
const labels = { Git: 'Git', Curl: 'curl', JQ: 'jq', Tar: 'tar', Unzip: 'unzip', Node: 'Node.js' }
</script>
<template>
  <div class="items">
    <strong>{{ t(item.Manifest ? 'Extended manifest' : 'Basic manifest') }}</strong>
    <span>{{ t('Revision') }} {{ item.Revision }}</span>
    <span>{{ item.Kind === 'libvirt' ? 'VirtIO' : 'QEMU Guest Agent' }}</span>
    <span>{{ t('Trust class') }} ({{ trustName(item.Manifest?.Trust) }})</span>
    <span v-if="item.DiskSlot">{{ item.DiskSlot }}</span>
    <Button v-if="!item.Locked" class="secondary" aria-haspopup="dialog" @click="editManifest">
      {{ t('Edit manifest') }}
    </Button>
  </div>
  <template v-if="item.Manifest">
    <div class="items">
      <span>{{ t('Minimum resources') }}</span>
      <span>{{ item.Manifest.CPUs }} vCPU</span>
      <span>{{ item.Manifest.MemoryMiB }} MiB RAM</span>
      <span>{{ item.Manifest.FreeRAMMiB ?? 256 }} MiB {{ t('Available RAM') }}</span>
      <span v-if="item.Manifest.Timezone">{{ item.Manifest.Timezone }}</span>
      <span>{{ item.Manifest.DiskGiB }} GiB {{ t('System disk') }}</span>
      <span>{{ item.Manifest.FreeMiB }} MiB {{ t('Free disk space') }}</span>
      <span v-if="item.Manifest.Checks?.RootFS">{{ t('Verify ext4 expansion') }}</span>
      <span v-if="item.Manifest.Checks?.Network">
        {{ t('Verify IP and provider MAC') }} {{ item.Manifest.GuestCIDR }}
      </span>
      <span v-if="item.Manifest.Checks?.DHCP">DHCP</span>
      <span v-if="item.Manifest.Checks?.GitHub">GitHub DNS / TLS</span>
      <template v-for="(_, key) in tools" :key="key">
        <span v-if="item.Manifest[key]">{{ labels[key] }}</span>
      </template>
    </div>
    <div v-if="item.Manifest.AgentSHA256" class="items">
      <span>Agent SHA-256</span>
      <code>{{ item.Manifest.AgentSHA256 }}</code>
    </div>
    <div v-if="item.Manifest.RunnerSHA256" class="items">
      <span>Runner.Listener SHA-256</span>
      <code>{{ item.Manifest.RunnerSHA256 }}</code>
    </div>
    <div v-if="item.Trial" class="items">
      <strong>{{ t('Template test') }}</strong>
      <RouterLink :to="'/admin/configuration?section=infrastructure&tab=instances#' + item.Trial.Instance">
        {{ item.Trial.Pool }} / {{ item.Trial.Instance }}
      </RouterLink>
      <span>
        {{
          t(item.Trial.Result || (item.Trial.State === 'deleted' ? 'No guest report' : 'Waiting for guest'))
        }}
      </span>
      <span>{{ t(item.Trial.State) }}</span>
      <span v-if="item.Trial.CheckedAt">{{ new Date(item.Trial.CheckedAt).toLocaleString() }}</span>
    </div>
    <div v-if="item.Trial?.Metrics?.CPUs" class="items">
      <strong>{{ t('Guest measurements') }}</strong>
      <span>{{ item.Trial.Metrics.CPUs }} vCPU</span>
      <span>{{ item.Trial.Metrics.RAMMiB }} MiB RAM</span>
      <span v-if="item.Trial.Metrics.FreeRAMMiB">
        {{ item.Trial.Metrics.FreeRAMMiB }} MiB {{ t('Available RAM') }}
      </span>
      <span v-if="item.Trial.Metrics.Timezone">{{ item.Trial.Metrics.Timezone }}</span>
      <strong v-if="item.Trial.Metrics.Docker">Docker</strong>
      <strong v-if="item.Trial.Metrics.Sudo">sudo</strong>
      <span>{{ item.Trial.Metrics.FreeMiB }} MiB {{ t('Free disk space') }}</span>
      <span v-if="item.Trial.Metrics.DiskMiB">
        {{ t('System disk') }} {{ item.Trial.Metrics.DiskMiB }} MiB
      </span>
      <span v-if="item.Trial.Metrics.PartitionMiB">
        {{ t('Root partition') }} {{ item.Trial.Metrics.PartitionMiB }} MiB
      </span>
      <span v-if="item.Trial.Metrics.FilesystemMiB">ext4 {{ item.Trial.Metrics.FilesystemMiB }} MiB</span>
      <span v-if="item.Trial.Metrics.Network">{{ t('IP and MAC verified') }}</span>
      <span v-if="item.Trial.Metrics.DHCP">DHCP ✓</span>
      <span v-if="item.Trial.Metrics.DNS">DNS ✓</span>
      <span v-if="item.Trial.Metrics.TLS">TLS ✓</span>
      <span v-for="name in item.Trial.Metrics.Tools" :key="name">{{ name }}</span>
    </div>
    <p v-if="item.Kind !== 'libvirt' && !item.ACLTokenID">
      {{ t('Enable automatic guest file access for the template test.') }}
    </p>
    <p
      v-else-if="
        item.Checked &&
        !item.Approved &&
        !(item.Trial?.State === 'deleted' && item.Trial.Result === 'Passed')
      "
    >
      {{ t('Activate a test pool to check one disposable VM before approval.') }}
      <RouterLink to="/admin/configuration?section=infrastructure&tab=pools">
        {{ t('Runner pools') }}
      </RouterLink>
    </p>
  </template>
  <SettingsDialog
    v-if="editing"
    :title="t('Edit manifest')"
    action="infra-provider-manifest"
    :submit-label="t('Save new revision')"
    @close="editing = false"
  >
    <input type="hidden" name="name" :value="item.Name" />
    <input type="hidden" name="version" :value="item.Revision" />
    <input type="hidden" name="infra_revision" :value="revision" />
    <strong>{{ item.Name }} / Linux {{ item.Arch }}</strong>
    <p>
      {{
        t('Saving resets approval. Pause and empty the pools first. Each new revision requires a test VM.')
      }}
    </p>
    <div class="grid">
      <label>
        {{ t('Trust class') }}
        <select name="trust" v-model="trust">
          <option v-for="mode in guestClasses" :key="mode" :value="mode">{{ trustName(mode) }}</option>
        </select>
      </label>
      <label>
        {{ t('Runner time zone (optional)') }}
        <input
          name="timezone"
          maxlength="80"
          placeholder="Europe/Berlin"
          :value="item.Manifest?.Timezone"
        />
      </label>
    </div>
    <p v-if="trust" role="alert">
      {{
        t(
          'These jobs can control the entire guest. Use a disposable VM and a private group of trusted repositories.',
        )
      }}
      <code>-guest-trust {{ trust }}</code>
    </p>
    <div class="grid">
      <label>
        {{ t('Minimum available RAM (MiB)') }}
        <input
          type="number"
          min="256"
          max="1048575"
          required
          name="free_ram"
          :value="item.Manifest?.FreeRAMMiB ?? 256"
        />
      </label>
      <label>
        {{ t('Minimum CPU cores') }}
        <input type="number" min="1" max="256" required name="min_cpu" :value="item.Manifest?.CPUs ?? 1" />
      </label>
      <label>
        {{ t('Minimum RAM (MiB)') }}
        <input
          type="number"
          min="512"
          max="1048576"
          required
          name="min_ram"
          :value="item.Manifest?.MemoryMiB ?? 1024"
        />
      </label>
      <label>
        {{ t('Minimum system disk (GiB)') }}
        <input
          type="number"
          min="2"
          :max="item.DiskGiB"
          required
          name="min_disk"
          :value="item.Manifest?.DiskGiB ?? Math.max(2, item.TemplateGiB || 0)"
        />
      </label>
      <label>
        {{ t('Minimum free disk space (MiB)') }}
        <input
          type="number"
          min="1024"
          :max="item.DiskGiB * 1024 - 1"
          required
          name="free_disk"
          :value="item.Manifest?.FreeMiB ?? 1024"
        />
      </label>
    </div>
    <strong>{{ t('Filesystem and network checks') }}</strong>
    <label class="items">
      <input name="root_fs" type="checkbox" value="yes" :checked="item.Manifest?.Checks?.RootFS" />
      {{ t('Verify ext4 expansion') }}
    </label>
    <small>
      {{ t('Install runrs-grow-root.service in the template. The runner must use the root filesystem.') }}
    </small>
    <label class="items">
      <input name="network_check" type="checkbox" value="yes" v-model="network" />
      {{ t('Verify IP and provider MAC') }}
    </label>
    <template v-if="network">
      <label>
        {{ t('Allowed guest subnet (optional CIDR)') }}
        <input
          name="guest_cidr"
          maxlength="49"
          placeholder="10.20.0.0/24"
          :value="item.Manifest?.GuestCIDR"
        />
      </label>
      <label class="items">
        <input name="dhcp" type="checkbox" value="yes" :checked="item.Manifest?.Checks?.DHCP" />
        {{ t('Require a DHCP address from systemd-networkd') }}
      </label>
    </template>
    <label class="items">
      <input name="github_tls" type="checkbox" value="yes" :checked="item.Manifest?.Checks?.GitHub" />
      {{ t('Check DNS and direct TLS access to github.com and api.github.com') }}
    </label>
    <p>{{ t('Required tools in the guest') }}</p>
    <div class="items">
      <label v-for="(field, key) in tools" :key="key" class="items">
        <input
          type="checkbox"
          :name="field"
          value="yes"
          :checked="item.Manifest ? item.Manifest[key] : key !== 'Node'"
        />
        {{ labels[key] }}
      </label>
    </div>
    <p>
      {{ t('The guest must match the selected rights. The agent checks write access and clock skew.') }}
    </p>
    <label>
      {{ t('Agent binary SHA-256 (optional)') }}
      <input name="agent_sha256" pattern="[a-fA-F0-9]{64}" :value="item.Manifest?.AgentSHA256" />
    </label>
    <label>
      {{ t('Runner.Listener SHA-256 (optional)') }}
      <input name="runner_sha256" pattern="[a-fA-F0-9]{64}" :value="item.Manifest?.RunnerSHA256" />
    </label>
  </SettingsDialog>
</template>
