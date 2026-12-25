<script setup lang="ts">
import ActionButton from './ActionButton.vue'
import Icon from './Icon.vue'
import { t } from './store'
import type { Config } from './api'
import Network from './Network.vue'
import GitHubApps from './GitHubApps.vue'
import HostSetup from './HostSetup.vue'

defineEmits<{ refresh: [] }>()
const { page } = defineProps<{ page: Config }>()
function mib(bytes: number) {
  return Math.floor(bytes / 1048576)
}
</script>
<template>
  <Network v-if="page.Title === 'Network'" :page="page" />
  <GitHubApps v-else-if="page.Title === 'GitHub Apps'" :page="page" />
  <HostSetup v-else-if="page.Title === 'Host setup'" :page="page" />

  <section v-else-if="page.Title === 'Runner profiles'" id="profiles">
    <h2>{{ t('Resource budgets') }}</h2>
    <p>
      {{
        t(
          'Choose budgets before downloading the host bundle. To change the runtime limits on a provisioned host, update its agent configuration as part of maintenance.',
        )
      }}
    </p>
    <details v-for="(profile, name) in page.Profiles" :key="name">
      <summary>{{ name }} ({{ profile.cpus }} CPU, {{ mib(profile.memory_bytes) }} MiB RAM)</summary>
      <form method="post" action="/admin/configuration">
        <input type="hidden" name="name" :value="name" />
        <div class="grid">
          <label>
            {{ t('CPU cores') }}
            <input name="cpus" type="number" min="1" max="256" :value="profile.cpus" required />
          </label>
          <label>
            {{ t('RAM (MiB)') }}
            <input name="ram_mib" type="number" min="128" :value="mib(profile.memory_bytes)" required />
          </label>
          <label>
            {{ t('Minimum free disk (MiB)') }}
            <input name="disk_mib" type="number" min="1" :value="mib(profile.min_free_bytes)" required />
          </label>
          <label>
            {{ t('Concurrent jobs for this profile') }}
            <input
              name="profile_parallel"
              type="number"
              min="1"
              max="64"
              :value="profile.parallel"
              required
            />
          </label>
        </div>
        <ActionButton name="action" value="profile">{{ t('Save budget') }}</ActionButton>
      </form>
    </details>
    <p>
      <RouterLink to="/admin/limits">{{ t('Manage host reserves and cache budgets') }}</RouterLink>
      .
    </p>
  </section>

  <section v-else-if="page.Title === 'Test workflow'" id="verify">
    <h2>{{ t('Run a test job') }}</h2>
    <p>
      {{
        t(
          'Before enabling starts under Scheduling, confirm that a private repository is selected and an approved host reports the requested profile. Save this workflow on the repository’s default branch. For the other profiles, use',
        )
      }}
      <code>rr-linux</code>
      ,
      <code>rr-android</code>
      , {{ t('or') }}
      <code>rr-macos</code>
      .
    </p>
    <p v-if="!Object.keys(page.Groups ?? {}).length">
      <RouterLink to="/admin/configuration?section=github">
        {{ t('Connect an organization first') }}
      </RouterLink>
    </p>
    <template v-for="app in page.Apps" :key="app.Name">
      <details v-for="item in app.Installations" :key="item.id">
        <summary>{{ item.organization }} ({{ t('Test workflow') }})</summary>
        <pre>
name: runrs-runr test
on: workflow_dispatch
permissions: {}
jobs:
  smoke:
    runs-on:
      group: {{ JSON.stringify(page.Groups?.[item.id] ?? '') }}
      labels: rr-general
    timeout-minutes: 5
    steps:
      - run: uname -sm</pre>
      </details>
    </template>
    <p>
      <RouterLink to="/">{{ t('Check observed jobs and runner assignments') }}</RouterLink>
      .
    </p>
  </section>
  <section v-else-if="page.Manifest">
    <p>
      {{
        t(
          'Review the App permissions at GitHub. After returning, install the App in the organization you want to connect.',
        )
      }}
    </p>
    <form method="post" :action="page.Target" target="_blank" rel="noopener noreferrer">
      <input type="hidden" name="manifest" :value="page.Manifest" />
      <button :title="t('Opens in a new tab')">
        {{ t('Continue to GitHub') }}
        <Icon name="external-link" />
      </button>
    </form>
    <p>
      <RouterLink to="/admin/configuration?section=github" @click="$emit('refresh')">
        {{ t('Cancel') }}
      </RouterLink>
    </p>
  </section>
</template>
