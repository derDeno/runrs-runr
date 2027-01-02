<script setup lang="ts">
import { computed } from 'vue'
import ActionButton from './ActionButton.vue'
import { lifecycleFields } from './lifecycle'
import type { Infrastructure, PoolUpdate } from './api'
import { t } from './store'
const { update, data, name } = defineProps<{ update: PoolUpdate; data: Infrastructure; name: string }>()
const draft = computed(() => update.Draft)
const provider = computed(() => draft.value && data.Providers[draft.value.Connection.ID])
const checked = computed(
  () =>
    provider.value?.Checked &&
    !provider.value.Locked &&
    provider.value.Revision === draft.value?.ProviderRevision,
)
</script>
<template>
  <p v-if="update.Through" class="items" role="status">
    <strong>{{ t('Rolling update') }}</strong>
    <span>{{ t('Previous revision') }} {{ update.Through }}</span>
    <span>{{ t('Previous VMs remaining') }} {{ update.Remaining }} / {{ update.Initial }}</span>
  </p>
  <template v-else-if="draft">
    <h3>{{ t('Update preview') }}</h3>
    <div class="items">
      <strong>{{ draft.Connection.ID }} ({{ t('Revision') }} {{ draft.ProviderRevision }})</strong>
      <span v-if="draft.TemplateID">{{ t('Template ID') }} {{ draft.TemplateID }}</span>
      <span>{{ draft.Storage }}</span>
      <span v-if="draft.VMID">VMID {{ draft.VMID }}–{{ draft.VMIDEnd }}</span>
      <code>{{ draft.TemplateRevision }}</code>
      <span v-for="target in draft.Alternatives" :key="target.Connection.ID">
        {{ target.Connection.ID }} / {{ target.Node }}
      </span>
    </div>
    <p class="items">
      <span>{{ draft.Resources.CPUs }} vCPU</span>
      <span>{{ draft.Resources.MemoryMiB }} MiB RAM</span>
      <span>{{ draft.Resources.DiskGiB }} GiB</span>
      <span v-if="draft.Resources.Sockets">{{ t('CPU sockets') }} {{ draft.Resources.Sockets }}</span>
      <span v-if="draft.Resources.CPUModel">{{ t('Host CPU') }}</span>
      <span v-if="draft.Resources.RequireFirewall">{{ t('NIC firewall') }}</span>
      <span v-if="draft.Resources.ReserveGiB">
        {{ t('Keep free on storage (GiB)') }} {{ draft.Resources.ReserveGiB }}
      </span>
      <span>{{ t('Maximum instances') }} {{ draft.MaxInstances }}</span>
      <span>{{ t('Parallel provisioning limit') }} {{ draft.MaxCreating }}</span>
      <span>{{ t('Prepared VMs in reserve') }} {{ draft.MinReady }}</span>
      <span>{{ t('Priority') }} {{ draft.Priority ?? 0 }}</span>
      <span>{{ t('Idle timeout (seconds)') }} {{ draft.IdleSeconds }}</span>
      <span>{{ t('Clone timeout (seconds)') }} {{ draft.CloneSeconds }}</span>
      <template v-for="[key, title] in lifecycleFields" :key="key">
        <span v-if="draft.Lifecycle?.[key]">{{ t(title) }} {{ draft.Lifecycle[key] }} s</span>
      </template>
    </p>
    <p class="items">
      <strong>{{ t('Maximum allocation') }}</strong>
      <span>{{ draft.Resources.CPUs * draft.MaxInstances }} vCPU</span>
      <span>{{ draft.Resources.MemoryMiB * draft.MaxInstances }} MiB RAM</span>
      <span>{{ draft.Resources.DiskGiB * draft.MaxInstances }} GiB</span>
    </p>
    <p v-if="!checked">{{ t('Discard this preview and check the new provider revision.') }}</p>
    <p v-else-if="update.Follow">{{ t('Automatic update on approval') }}</p>
    <form class="inline items" method="post" action="/admin/configuration">
      <input type="hidden" name="infra_revision" :value="data.Revision" />
      <input type="hidden" name="version" :value="data.Versions[name]" />
      <input type="hidden" name="name" :value="name" />
      <ActionButton
        v-if="checked && provider?.Approved"
        name="action"
        value="infra-rollout"
        :disabled="data.RestoreLocked"
        :data-confirm="t('Replace old VMs gradually and permanently delete them after their jobs finish?')"
        :data-confirm-subject="name"
      >
        {{ t('Start rolling update') }}
      </ActionButton>
      <ActionButton
        v-else-if="checked && !update.Follow"
        name="action"
        value="infra-follow"
        :disabled="data.RestoreLocked"
        :data-confirm="
          t(
            'Start this update automatically when this exact template revision is approved? Old VMs will be permanently deleted after their jobs finish.',
          )
        "
        :data-confirm-subject="name"
      >
        {{ t('Update on template approval') }}
      </ActionButton>
      <ActionButton
        name="action"
        value="infra-discard-update"
        class="secondary"
        :data-confirm="t('Discard this update and any automatic switch?')"
        :data-confirm-subject="name"
      >
        {{ t('Discard update') }}
      </ActionButton>
    </form>
  </template>
</template>
