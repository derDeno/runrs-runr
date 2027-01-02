<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { t } from './store'
import ActionButton from './ActionButton.vue'
import type { Page } from './api'

type Archive = {
  ID: string
  Path: string
  Origin: string
  Check: string
  SHA256: string
  LastUsed: string
  Size: number
  Hits: number
  Pinned: boolean
  Platform: string
  Package: string
  Version: string
}
type Host = {
  Desired: string
  Reported: string
  Mode: string
  Fallback: boolean
  Fresh: boolean
  Supported: boolean
}
const { page } = defineProps<{
  page: Page & {
    Source?: string
    Revision: number
    Origin: string
    Preferred: boolean
    Available: boolean
    Compatible: boolean
    Hosts: Record<string, Host>
    Pools?: Record<string, string>
    GuestStats?: Record<string, { Mirror: number; Direct: number; Blocked: number }>
    Pins: Record<string, string> | null
    Status: {
      Sources?: string[]
      ScopedPurge?: boolean
      Build: string
      API: number
      Problem: string
      Limits: {
        Enabled: boolean
        Budget: number
        MaxFile: number
        Parallel: number
        TimeoutSeconds: number
        MaxAgeDays: number
      }
      Used: number
      Free: number
      Hits: number
      Misses: number
      Failed: number
      External: number
      Active: number
    }
    Objects: { Items: Archive[] | null; More: boolean }
    IncludePins: boolean
    PurgePackage?: string
    AllSources?: boolean
    Result: { ID: string; State: string; Count: number; Total: number; Bytes: number; Preview: string }
  }
}>()
defineEmits<{ refresh: [] }>()
const route = useRoute()
const scope = ref('source')
const source = computed(() => page.Source || 'playwright')
watch([source, () => page.Status.ScopedPurge, () => page.Status.Sources?.length], () => {
  scope.value = 'source'
})
const names: Record<string, string> = {
  playwright: 'Playwright',
  npm: 'npm',
  apt: 'Ubuntu APT',
  pypi: 'PyPI',
  node: 'Node.js',
  flutter: 'Flutter',
  android: 'Android',
  maven: 'Maven Central',
  gradle: 'Gradle',
}
const examples: Record<string, string> = {
  playwright: 'builds/chromium/1169/chromium-linux.zip',
  npm: 'is-number/-/is-number-7.0.0.tgz',
  apt: 'archive/dists/noble/InRelease',
  pypi: 'simple/idna/',
  node: 'dist/v22.14.0/node-v22.14.0-linux-arm64.tar.gz',
}
const number = computed(() => Math.max(0, Number(route.query.page) || 0))
const metrics = [
  ['Used', 'Stored'],
  ['Free', 'Disk free'],
  ['External', 'Downloaded'],
  ['Hits', 'Hits'],
  ['Misses', 'Misses'],
  ['Failed', 'Failed'],
  ['Active', 'Active downloads'],
] as const
const limits = [
  ['Budget', 'budget', 'Budget (bytes)'],
  ['MaxFile', 'file', 'File limit (bytes)'],
  ['Parallel', 'parallel', 'Concurrent downloads'],
  ['TimeoutSeconds', 'timeout', 'Timeout (seconds)'],
  ['MaxAgeDays', 'age', 'Maximum idle days'],
] as const
const actions = { verify: 'Verify', reload: 'Reload archive', pin: 'Pin', unpin: 'Unpin', delete: 'Delete' }
const bytes = (n: number) =>
  n < 1048576
    ? n.toLocaleString() + ' B'
    : (n / 1048576).toLocaleString(undefined, { maximumFractionDigits: 2 }) + ' MiB'
</script>
<template>
  <section>
    <div class="row">
      <h2>{{ names[source] }}</h2>
      <button class="secondary" @click="$emit('refresh')">{{ t('Refresh') }}</button>
    </div>
    <nav v-if="(page.Status.Sources?.length || 0) > 1" class="items" :aria-label="t('Cache sources')">
      <template v-for="name in page.Status.Sources" :key="name">
        <strong v-if="name === source" aria-current="page">{{ names[name] }}</strong>
        <RouterLink v-else custom :to="{ query: { source: name } }" v-slot="{ href, navigate }">
          <a :href="href" @click="navigate">{{ names[name] }}</a>
        </RouterLink>
      </template>
    </nav>
    <p v-if="source !== 'playwright'">
      {{ t('Use this source only in workflows that explicitly select it.') }}
      <RouterLink v-if="!page.Available" to="/admin/cache">Playwright</RouterLink>
    </p>
    <p v-if="!page.Available" role="status">
      {{ t('Cache service unavailable. Check the management address and token.') }}
    </p>
    <p v-else-if="!page.Compatible" role="alert">
      {{ t('Unsupported management API. Cache operations are disabled.') }} (v{{ page.Status.API }})
    </p>
    <template v-else>
      <p class="items">
        <span>{{ page.Status.Build }} (API v{{ page.Status.API }})</span>
        <strong>{{ t(page.Status.Limits.Enabled ? 'Enabled' : 'Off') }}</strong>
        <span v-if="page.Status.Problem">{{ t(page.Status.Problem) }}</span>
      </p>
      <div class="items">
        <span v-for="([key, label], i) in metrics" :key="key">
          {{ t(label) }}
          <strong>{{ i < 3 ? bytes(page.Status[key]) : page.Status[key] }}</strong>
        </span>
      </div>
      <details>
        <summary>{{ t('Source and limits') }}</summary>
        <form method="post" action="/admin/cache">
          <label class="check">
            <input name="enabled" type="checkbox" :checked="page.Status.Limits.Enabled" />
            {{ t('Enable downloads for this source') }}
          </label>
          <div class="grid">
            <label v-for="[key, name, label] in limits" :key="name">
              {{ t(label) }}
              <input type="number" required min="1" :name="name" :value="page.Status.Limits[key]" />
            </label>
          </div>
          <ActionButton
            name="action"
            value="limits"
            :data-confirm="t('Apply limits and allow automatic cleanup?')"
          >
            {{ t('Save limits') }}
          </ActionButton>
        </form>
      </details>
    </template>
  </section>
  <section v-if="source === 'playwright'">
    <h2>{{ t('Playwright downloads') }}</h2>
    <h3>{{ t('Linux hosts') }}</h3>
    <p>
      {{
        t('Apply a profile update to each host after saving. Unreachable caches are skipped at job start.')
      }}
    </p>
    <form method="post" action="/admin/cache">
      <input type="hidden" name="revision" :value="page.Revision" />
      <label>
        {{ t('Download origin') }}
        <input type="url" name="origin" placeholder="https://cache.example.net:8443" :value="page.Origin" />
      </label>
      <label class="check">
        <input type="checkbox" name="preferred" :checked="page.Preferred" />
        {{ t('Prefer the cache by default') }}
      </label>
      <div v-for="(host, name) in page.Hosts" :key="name" class="grid">
        <label>
          {{ name }}
          <select :name="'mode.' + name" :value="host.Mode">
            <option value="">{{ t('Inherit') }}</option>
            <option value="off">{{ t('Off') }}</option>
            <option value="preferred">{{ t('Preferred') }}</option>
          </select>
        </label>
        <div>
          <small>{{ t('Desired') }} {{ host.Desired || t('Off') }}</small>
          <small>
            {{ t('Reported') }}
            {{
              !host.Fresh
                ? t('No fresh report')
                : !host.Supported
                  ? t('Update agent')
                  : host.Reported || t('Off')
            }}
          </small>
          <small v-if="host.Fallback">
            {{ t('Last job used direct downloads because the cache was unreachable.') }}
          </small>
        </div>
      </div>
      <template v-if="Object.keys(page.Pools ?? {}).length">
        <h3>{{ t('Runner pools') }}</h3>
        <p>
          {{
            t(
              'New guest sessions check Playwright before registration. Preferred allows direct downloads during outages. Required waits for the cache. Certificate and access errors block both modes.',
            )
          }}
        </p>
        <label v-for="(mode, name) in page.Pools" :key="name">
          {{ name }}
          <select :name="'pool.' + name" :value="mode">
            <option value="off">{{ t('Off') }}</option>
            <option value="preferred">{{ t('Preferred') }}</option>
            <option value="required">{{ t('Required') }}</option>
          </select>
          <small v-if="page.GuestStats" class="items">
            <span>{{ t('Guest decisions in 24 hours') }}</span>
            <span>{{ t('Mirror') }} {{ page.GuestStats[name]?.Mirror ?? 0 }}</span>
            <span>{{ t('Direct fallback') }} {{ page.GuestStats[name]?.Direct ?? 0 }}</span>
            <span>{{ t('Blocked') }} {{ page.GuestStats[name]?.Blocked ?? 0 }}</span>
          </small>
        </label>
      </template>
      <ActionButton name="action" value="settings">
        {{ t(Object.keys(page.Pools ?? {}).length ? 'Save download settings' : 'Save host settings') }}
      </ActionButton>
    </form>
  </section>
  <template v-if="page.Compatible">
    <section>
      <h2>{{ t('Files') }}</h2>
      <form method="post" action="/admin/cache">
        <input type="hidden" name="revision" :value="page.Revision" />
        <label>
          {{ t('Exact path within this source') }}
          <input name="path" required :placeholder="examples[source]" list="pins" />
        </label>
        <datalist id="pins"><option v-for="path in page.Pins" :key="path" :value="path" /></datalist>
        <div class="items">
          <label class="check">
            <input name="pin" type="checkbox" />
            {{ t('Pin after verification') }}
          </label>
          <ActionButton name="action" value="prefetch">{{ t('Prefetch') }}</ActionButton>
        </div>
      </form>
      <p v-if="page.Result.ID" class="items" role="status">
        {{ t(page.Result.State) }}
        <span v-if="page.Result.Total">
          {{ bytes(page.Result.Bytes) }} / {{ bytes(page.Result.Total) }}
        </span>
        <button v-if="route.query.task === page.Result.ID" class="secondary" @click="$emit('refresh')">
          {{ t('Check task') }}
        </button>
        <RouterLink v-else :to="{ query: { source, task: page.Result.ID } }">
          {{ t('Check task') }}
        </RouterLink>
      </p>
      <details v-if="page.Pins && Object.keys(page.Pins).length">
        <summary>{{ t('Saved pin requests') }}</summary>
        <code v-for="path in page.Pins" :key="path">{{ path }}</code>
      </details>
      <form method="get" action="/admin/cache" class="fields">
        <input type="hidden" name="source" :value="source" />
        <label
          v-for="[key, label] in [
            ['package', 'Package'],
            ['version', 'Version'],
            ['platform', 'Platform'],
          ]"
          :key="key"
        >
          {{ t(label) }}
          <input :name="key" :value="route.query[key]" />
        </label>
        <label>
          {{ t('Pinned') }}
          <select name="pin" :value="route.query.pin || ''">
            <option value="">{{ t('All') }}</option>
            <option value="true">{{ t('Yes') }}</option>
            <option value="false">{{ t('No') }}</option>
          </select>
        </label>
        <ActionButton class="secondary">{{ t('Filter') }}</ActionButton>
      </form>
      <p v-if="!page.Objects.Items?.length">{{ t('No matching files.') }}</p>
      <details v-for="o in page.Objects.Items" :key="o.ID">
        <summary>{{ o.Path }} ({{ bytes(o.Size) }}{{ o.Pinned ? ', ' + t('Pinned') : '' }})</summary>
        <p class="items">
          <span v-if="o.Package">{{ t('Package') }} {{ o.Package }}</span>
          <span v-if="o.Version">{{ t('Version') }} {{ o.Version }}</span>
          <span>{{ o.Platform }}</span>
          <span>{{ t('Hits') }} {{ o.Hits }}</span>
          <span>{{ t('Last used') }} {{ new Date(o.LastUsed).toLocaleString() }}</span>
        </p>
        <small>{{ o.Origin }}</small>
        <small>{{ o.Check }}</small>
        <code>{{ o.SHA256 }}</code>
        <form method="post" action="/admin/cache" class="items">
          <input type="hidden" name="revision" :value="page.Revision" />
          <input type="hidden" name="id" :value="o.ID" />
          <template v-for="(label, key) in actions" :key="key">
            <ActionButton
              v-if="key !== (o.Pinned ? 'pin' : 'unpin')"
              class="secondary"
              name="action"
              :value="key"
              :disabled="o.Pinned && key === 'delete'"
              :data-confirm="
                key === 'delete'
                  ? t('Delete this archive?')
                  : key === 'unpin'
                    ? t('Remove protection from this archive?')
                    : undefined
              "
              :data-confirm-subject="o.Path"
            >
              {{ t(label) }}
            </ActionButton>
          </template>
        </form>
      </details>
      <div class="items">
        <RouterLink v-if="number" :to="{ query: { ...route.query, page: number - 1 } }">
          {{ t('Previous') }}
        </RouterLink>
        <RouterLink v-if="page.Objects.More" :to="{ query: { ...route.query, page: number + 1 } }">
          {{ t('Next') }}
        </RouterLink>
      </div>
    </section>
    <section>
      <h2>{{ t('Cache cleanup') }}</h2>
      <form method="post" action="/admin/cache" class="items">
        <label v-if="page.Status.ScopedPurge">
          {{ t('Scope') }}
          <select v-model="scope">
            <option value="source">{{ names[source] }}</option>
            <option value="package">{{ t('One package') }} ({{ names[source] }})</option>
            <option v-if="(page.Status.Sources?.length || 0) > 1" value="all">
              {{ t('All configured sources') }}
            </option>
          </select>
        </label>
        <span v-else>{{ names[source] }}</span>
        <label v-if="scope === 'package'">
          {{ t('Exact package name') }}
          <input name="purgePackage" required maxlength="1024" />
        </label>
        <input v-if="scope === 'all'" type="hidden" name="all" />
        <label class="check">
          <input type="checkbox" name="include" />
          {{ t('Include pinned archives') }}
        </label>
        <ActionButton class="secondary" name="action" value="preview">
          {{ t('Preview cleanup') }}
        </ActionButton>
      </form>
      <form v-if="page.Result.Preview" method="post" action="/admin/cache" class="items">
        <input type="hidden" name="revision" :value="page.Revision" />
        <input type="hidden" name="preview" :value="page.Result.Preview" />
        <input v-if="page.IncludePins" type="hidden" name="include" />
        <input v-if="page.AllSources" type="hidden" name="all" />
        <input v-if="page.PurgePackage" type="hidden" name="purgePackage" :value="page.PurgePackage" />
        <strong>
          {{ page.AllSources ? t('All configured sources') : names[source] }} {{ page.PurgePackage }}
        </strong>
        <span>{{ t('Files') }} {{ page.Result.Count }} ({{ bytes(page.Result.Bytes) }})</span>
        <ActionButton
          :disabled="!page.Result.Count"
          name="action"
          value="purge"
          :data-confirm="
            (page.AllSources ? t('All configured sources') : names[source]) +
            (page.PurgePackage ? ' / ' + page.PurgePackage : '') +
            ' — ' +
            t(
              page.IncludePins
                ? 'Delete these archives including pins?'
                : 'Delete these unpinned archives?',
            )
          "
        >
          {{ t('Delete') }}
        </ActionButton>
      </form>
    </section>
  </template>
</template>
<style scoped>
section {
  overflow-wrap: anywhere;
}
details,
form {
  margin-top: 1rem;
}
details {
  border-top: 1px solid var(--line);
  padding-top: 0.8rem;
}
code,
small {
  display: block;
}
</style>
