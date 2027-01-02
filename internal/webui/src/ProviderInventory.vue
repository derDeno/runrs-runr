<script setup lang="ts">
import { ref, onMounted, onUnmounted } from 'vue'
import { useRouter } from 'vue-router'
import Button from 'primevue/button'
import { t, useUI } from './store'
import type { Config, VMProvider } from './api'

type Placement = {
  Node: string
  Template: string
  TemplateID: number
  Storage: string
  Bridge: string
  VLAN: number
  DiskGiB: number
  FreeGiB: number
  Firewall: boolean
  MaxCPU: number
  MemoryMiB: number
}
type Inventory = { Targets: Placement[] | null; Pools: string[] | null; Version: string; NextVMID: number }
const props = defineProps<{ item?: VMProvider; kvm?: boolean }>()
const ui = useUI(),
  router = useRouter()
const root = ref<HTMLElement>(),
  busy = ref(false),
  inventory = ref<Inventory>(),
  index = ref(0),
  pool = ref('')
const fields = props.kvm ? ['remote'] : ['endpoint', 'token_id', 'token', 'ca', 'system_ca']
let form: HTMLFormElement, request: AbortController | undefined
function invalidate(e: Event) {
  if (!fields.includes((e.target as HTMLInputElement).name)) return
  request?.abort()
  busy.value = false
  inventory.value = undefined
}
onMounted(() => {
  form = root.value!.closest('form')!
  form.addEventListener('input', invalidate)
  form.addEventListener('change', invalidate)
})
onUnmounted(() => {
  request?.abort()
  form.removeEventListener('input', invalidate)
  form.removeEventListener('change', invalidate)
})
function input(key: string) {
  return form.elements.namedItem(key) as HTMLInputElement
}
async function load() {
  const page = ui.page as Config
  const body = new URLSearchParams({
    action: 'infra-inventory',
    kind: props.kvm ? 'libvirt' : 'proxmox',
    name: props.item?.Name ?? '',
    version: input('version').value,
    infra_revision: input('infra_revision').value,
    revision: String(page.Revision),
    csrf: page.CSRF,
  })
  for (const key of fields) {
    const el = input(key)
    if (el && (el.type !== 'checkbox' || el.checked)) body.set(key, el.value)
  }
  const controller = new AbortController()
  request = controller
  busy.value = true
  inventory.value = undefined
  try {
    const res = await fetch('/api/admin/configuration', { method: 'POST', body, signal: controller.signal })
    if (res.status === 401) return void router.replace('/login')
    if (!res.ok) throw Error()
    const data: Inventory = await res.json()
    if (controller.signal.aborted) return
    data.Targets?.sort(
      (a, b) =>
        b.FreeGiB - a.FreeGiB ||
        a.Node.localeCompare(b.Node) ||
        a.TemplateID - b.TemplateID ||
        a.Template.localeCompare(b.Template) ||
        a.Bridge.localeCompare(b.Bridge) ||
        a.Storage.localeCompare(b.Storage),
    )
    index.value = 0
    pool.value = props.kvm
      ? ''
      : input('resource_pool').value || (data.Pools?.length === 1 ? data.Pools[0] : '')
    inventory.value = data
  } catch {
    if (!controller.signal.aborted)
      ui.notify('Could not read the provider inventory. Check the connection and permissions.', true)
  } finally {
    if (!controller.signal.aborted) busy.value = false
  }
}
const emit = defineEmits<{ apply: [placement: Placement, pool: string, vmid: number] }>()
function apply(auto: boolean) {
  const data = inventory.value!
  const list = data.Targets ?? []
  const template = input(props.kvm ? 'template' : 'template_id').value
  const limit = Number(input('disk_limit').value)
  const chosen = auto
    ? list.findIndex(
        (p) =>
          p.FreeGiB >= limit &&
          p.DiskGiB <= limit &&
          (!template || template === String(props.kvm ? p.Template : p.TemplateID)) &&
          (!input('bridge').value || input('bridge').value === p.Bridge),
      )
    : index.value
  const p = list[chosen]
  if (!p) return ui.notify('No placement fits the template, network and disk limit.', true)
  index.value = chosen
  emit('apply', p, pool.value, data.NextVMID)
  ui.notify('Selection applied. Review the fields before saving.')
}
</script>
<template>
  <div ref="root">
    <Button type="button" class="secondary" data-inventory :disabled="busy" @click="load">
      {{ busy ? t('Reading inventory…') : t('Read provider inventory') }}
    </Button>
    <template v-if="inventory">
      <p v-if="!inventory.Targets?.length">{{ t('No compatible placement is visible.') }}</p>
      <template v-else>
        <p v-if="!kvm">PVE {{ inventory.Version }}, {{ t('Suggested VMID') }} {{ inventory.NextVMID }}</p>
        <label>
          {{ t('Compatible placement') }}
          <select v-model="index">
            <option v-for="(p, i) in inventory.Targets" :key="i" :value="i">
              {{
                [
                  p.Node,
                  p.TemplateID || '',
                  p.Template,
                  p.Storage,
                  p.Bridge,
                  p.VLAN ? 'VLAN ' + p.VLAN : '',
                  p.Firewall ? t('NIC firewall') : '',
                  p.DiskGiB + ' GiB',
                  p.FreeGiB + ' GiB ' + t('free'),
                  p.MaxCPU ? p.MaxCPU + ' vCPU' : '',
                  p.MemoryMiB ? p.MemoryMiB + ' MiB RAM' : '',
                ]
                  .filter(Boolean)
                  .join(' / ')
              }}
            </option>
          </select>
        </label>
        <label v-if="inventory.Pools?.length">
          {{ t('Resource pool') }}
          <select v-model="pool">
            <option value="">{{ t('Keep current value') }}</option>
            <option v-for="name in inventory.Pools" :key="name">{{ name }}</option>
          </select>
        </label>
        <small>
          {{
            t(
              'Automatic selection keeps the specified template and prefers the most free storage within the disk limit.',
            )
          }}
        </small>
        <div class="items">
          <Button type="button" class="secondary" @click="apply(false)">{{ t('Apply selection') }}</Button>
          <Button type="button" data-auto-placement @click="apply(true)">
            {{ t('Choose automatically') }}
          </Button>
        </div>
      </template>
    </template>
  </div>
</template>
