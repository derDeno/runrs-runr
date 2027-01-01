<script setup lang="ts">
import Button from 'primevue/button'
import InputText from 'primevue/inputtext'
import { computed, ref } from 'vue'
import CopyableCode from './CopyableCode.vue'
import EditButton from './EditButton.vue'
import SettingsDialog from './SettingsDialog.vue'
import Icon from './Icon.vue'
import { t } from './store'
import type { Config } from './api'
import Infrastructure from './Infrastructure.vue'
import Network from './Network.vue'
import GitHubApps from './GitHubApps.vue'
import HostSetup from './HostSetup.vue'

defineEmits<{ refresh: [] }>()
const { page } = defineProps<{ page: Config }>()
const editing = ref('')
const profile = computed(() => page.Profiles[editing.value])
function mib(bytes: number) {
  return Math.floor(bytes / 1048576)
}

const testProfile = computed(() => {
  const available = Object.values(page.Hosts ?? {}).flatMap((host) => host.Profiles ?? [])
  return available.includes('linux') ? 'linux' : available[0] || 'linux'
})
function testWorkflow(group: string) {
  return `name: runrs-runr test
on: workflow_dispatch
permissions: {}
jobs:
  smoke:
    runs-on:
      group: ${JSON.stringify(group)}
      labels: rr-${testProfile.value}
    timeout-minutes: 5
    steps:
      - run: uname -sm`
}
</script>
<template>
  <Infrastructure
    v-if="page.Title === 'Infrastructure' && page.Infrastructure"
    :page="page"
    :data="page.Infrastructure"
    @refresh="$emit('refresh')"
  />
  <Network v-else-if="page.Title === 'Network'" :page="page" />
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
    <div class="settings-table">
      <table :aria-label="t('Resource budgets')">
        <thead>
          <tr>
            <th>{{ t('Profile') }}</th>
            <th>{{ t('CPU cores') }}</th>
            <th>{{ t('RAM (MiB)') }}</th>
            <th>{{ t('Minimum free disk (MiB)') }}</th>
            <th>{{ t('Limit across all hosts') }}</th>
            <th>{{ t('Actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(item, name) in page.Profiles" :key="name">
            <td>
              <strong>{{ name }}</strong>
            </td>
            <td :data-label="t('CPU cores')">{{ item.cpus }}</td>
            <td :data-label="t('RAM (MiB)')">{{ mib(item.memory_bytes) }}</td>
            <td :data-label="t('Minimum free disk (MiB)')">{{ mib(item.min_free_bytes) }}</td>
            <td :data-label="t('Limit across all hosts')">{{ item.parallel }}</td>
            <td>
              <EditButton @click="editing = name" />
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <SettingsDialog
      v-if="editing"
      :title="t('Resource budgets') + ' (' + editing + ')'"
      action="profile"
      :submit-label="t('Save budget')"
      @close="editing = ''"
    >
      <input type="hidden" name="name" :value="editing" />
      <div class="grid">
        <label>
          {{ t('CPU cores') }}
          <InputText
            autofocus
            name="cpus"
            type="number"
            min="1"
            max="256"
            :model-value="String(profile.cpus)"
            required
          />
        </label>
        <label>
          {{ t('RAM (MiB)') }}
          <InputText
            name="ram_mib"
            type="number"
            :min="page.LinuxProfiles[editing]?.Docker ? 256 : 128"
            :model-value="String(mib(profile.memory_bytes))"
            required
          />
        </label>
        <label>
          {{ t('Minimum free disk (MiB)') }}
          <InputText
            name="disk_mib"
            type="number"
            min="1"
            :model-value="String(mib(profile.min_free_bytes))"
            required
          />
        </label>
        <label>
          {{ t('Limit across all hosts') }}
          <InputText
            name="profile_parallel"
            type="number"
            min="1"
            max="64"
            :model-value="String(profile.parallel)"
            required
          />
        </label>
      </div>
    </SettingsDialog>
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
          'Before turning on Scheduling in the top bar, confirm that a private repository is selected and an approved host reports the requested profile. Save this workflow on the repository’s default branch. For the other profiles, use',
        )
      }}
      <span class="items">
        <code v-for="name in Object.keys(page.Profiles).filter((key) => key !== testProfile)" :key="name">
          rr-{{ name }}
        </code>
      </span>
    </p>
    <p v-if="!Object.keys(page.Groups ?? {}).length">
      <RouterLink to="/admin/configuration?section=github">
        {{ t('Connect an organization first') }}
      </RouterLink>
    </p>
    <template v-for="app in page.Apps" :key="app.Name">
      <details v-for="item in app.Installations" :key="item.id">
        <summary>{{ item.organization }} ({{ t('Test workflow') }})</summary>
        <CopyableCode
          preformatted
          :value="testWorkflow(page.Groups?.[item.id] ?? '')"
          label="Copy workflow"
          copied="Workflow copied."
        />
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
      <Button type="submit" :title="t('Opens in a new tab')">
        {{ t('Continue to GitHub') }}
        <Icon name="external-link" />
      </Button>
    </form>
    <p>
      <RouterLink to="/admin/configuration?section=github" @click="$emit('refresh')">
        {{ t('Cancel') }}
      </RouterLink>
    </p>
  </section>
</template>
