<script setup lang="ts">
import Button from 'primevue/button'
import Checkbox from 'primevue/checkbox'
import InputText from 'primevue/inputtext'
import Textarea from 'primevue/textarea'
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import SettingsDialog from './SettingsDialog.vue'
import Icon from './Icon.vue'
import ActionButton from './ActionButton.vue'
import CopyableCode from './CopyableCode.vue'
import ExternalLink from './ExternalLink.vue'
import { t } from './store'
import type { Config } from './api'

const { page } = defineProps<{ page: Config }>()
const router = useRouter()
const dialog = ref<'create' | 'import'>()
const managing = ref<string>()
</script>
<template>
  <section id="github">
    <div class="row">
      <h2>{{ t('GitHub Apps and organizations') }}</h2>
      <div class="items">
        <Button class="secondary" aria-haspopup="dialog" @click="dialog = 'import'">
          {{ t('Import an existing GitHub App') }}
        </Button>
        <Button aria-haspopup="dialog" @click="dialog = 'create'">
          <Icon name="plus" />
          {{ t('Create a GitHub App') }}
        </Button>
      </div>
    </div>
    <p v-if="!page.Apps?.length">{{ t('No GitHub Apps configured.') }}</p>
    <div v-for="app in page.Apps" :key="app.Name" class="github-app">
      <div class="row">
        <h3>{{ app.Name }}</h3>
        <Button
          class="secondary"
          aria-haspopup="dialog"
          :aria-label="t('Manage app') + ' (' + app.Name + ')'"
          @click="managing = app.Name"
        >
          <Icon name="sliders" />
          {{ t('Manage app') }}
        </Button>
      </div>
      <div v-if="app.Installations?.length" class="settings-table">
        <table :aria-label="t('Organizations') + ' (' + app.Name + ')'">
          <thead>
            <tr>
              <th>{{ t('Organization') }}</th>
              <th>{{ t('Runner group') }}</th>
              <th>{{ t('Selected repositories') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="install in app.Installations" :key="install.id">
              <td>
                <strong>{{ install.organization }}</strong>
              </td>
              <td :data-label="t('Runner group')">{{ page.Groups?.[install.id] || '—' }}</td>
              <td :data-label="t('Selected repositories')">{{ install.repositories?.length ?? 0 }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else>{{ t('No GitHub organizations connected.') }}</p>
      <SettingsDialog
        v-if="managing === app.Name"
        :title="t('Manage app') + ' (' + app.Name + ')'"
        @close="managing = undefined"
      >
        <div class="items">
          <ExternalLink :href="'https://github.com/apps/' + app.Slug + '/installations/new'">
            {{ t('Install on GitHub') }}
          </ExternalLink>
          <RouterLink
            aria-haspopup="dialog"
            :to="{ path: '/admin/configuration', query: { app: app.Name } }"
          >
            {{ t('Choose organization') }}
          </RouterLink>
        </div>
        <template v-if="app.HookURL">
          <h3>{{ t('Webhook URL') }}</h3>
          <CopyableCode :value="app.HookURL" label="Copy webhook URL" copied="Webhook URL copied." />
        </template>
        <form class="inline" method="post" action="/admin/configuration">
          <input type="hidden" name="app" :value="app.Name" />
          <ActionButton
            name="action"
            value="remove-app"
            aria-haspopup="dialog"
            :data-confirm-subject="app.Name"
            :data-confirm="
              t('Remove this GitHub App and disconnect its organizations from the controller?')
            "
          >
            <Icon name="trash" />
            {{ t('Remove from controller') }}
          </ActionButton>
        </form>
      </SettingsDialog>
    </div>
    <SettingsDialog
      v-if="page.SelectedApp"
      :title="t('Choose organization') + ' (' + page.SelectedApp + ')'"
      @close="router.replace('/admin/configuration?section=github')"
    >
      <form v-if="page.Installations?.length" method="get" action="/admin/configuration">
        <input type="hidden" name="app" :value="page.SelectedApp" />
        <label>
          {{ t('GitHub organization') }}
          <select name="installation" autofocus required>
            <option value="">{{ t('Select an organization') }}</option>
            <option
              v-for="item in page.Installations"
              :key="item.ID"
              :value="item.ID"
              :selected="item.ID === page.SelectedInstallation.ID"
            >
              {{ item.Organization }}
            </option>
          </select>
        </label>
        <Button type="submit">{{ t('Load repositories and runner groups') }}</Button>
      </form>
      <p v-else>
        {{ t('Install this App in the GitHub organization, then choose the organization again.') }}
      </p>
      <form v-if="page.SelectedInstallation.ID" method="post" action="/admin/configuration">
        <input type="hidden" name="app" :value="page.SelectedApp" />
        <input type="hidden" name="installation" :value="page.SelectedInstallation.ID" />
        <fieldset>
          <legend>{{ t('Private repositories for') }} {{ page.SelectedInstallation.Organization }}</legend>
          <label v-for="repo in page.Repositories" :key="repo.id" class="check">
            <Checkbox binary name="repositories" :value="repo.id" />
            {{ repo.name }}
          </label>
          <p v-if="!page.Repositories?.length">
            {{ t('In the organization settings on GitHub, give this app access to a private repository.') }}
          </p>
        </fieldset>
        <div class="grid">
          <label>
            {{ t('Runner group') }}
            <select name="group">
              <option value="create">{{ t('Create a new private group') }}</option>
              <option v-for="group in page.RunnerGroups" :key="group.ID" :value="group.ID">
                {{ group.Name }}
              </option>
            </select>
          </label>
          <label>
            {{ t('New group name') }}
            <InputText name="group_name" model-value="runrs-runr" pattern="[a-z0-9][a-z0-9\-]{0,47}" />
          </label>
        </div>
        <ActionButton name="action" value="connect">
          {{ t('Save organization and runner group') }}
        </ActionButton>
      </form>
    </SettingsDialog>
    <SettingsDialog
      v-if="dialog === 'create'"
      :title="t('Create a GitHub App')"
      action="manifest"
      :submit-label="t('Prepare GitHub registration')"
      @close="dialog = undefined"
    >
      <div class="grid">
        <label>
          {{ t('App name') }}
          <InputText
            name="name"
            autofocus
            required
            pattern="[a-z0-9][a-z0-9\-]{0,47}"
            placeholder="runrs-runr-ci"
          />
        </label>
        <label>
          {{ t('Owning organization, optional') }}
          <InputText
            name="owner"
            pattern="[a-z0-9][a-z0-9\-]{0,47}"
            :placeholder="t('Leave empty for your GitHub account')"
          />
        </label>
      </div>
      <label class="check">
        <Checkbox binary name="multi_org" value="true" />
        {{ t('Allow other organizations to install this GitHub App') }}
      </label>
    </SettingsDialog>
    <SettingsDialog
      v-if="dialog === 'import'"
      :title="t('Import an existing GitHub App')"
      action="app"
      :submit-label="t('Verify and save App')"
      @close="dialog = undefined"
    >
      <p>
        {{
          t(
            'Use the same app name when replacing its credentials. The app needs Actions read, organization Self-hosted runners write, and the Workflow job webhook subscription.',
          )
        }}
      </p>
      <div class="grid">
        <label>
          {{ t('Local app name') }}
          <InputText name="name" autofocus required pattern="[a-z0-9][a-z0-9\-]{0,47}" />
        </label>
        <label>
          GitHub Client ID
          <InputText name="client_id" required />
        </label>
      </div>
      <label>
        {{ t('Private key (PEM)') }}
        <Textarea name="private_key" rows="4" required spellcheck="false" />
      </label>
      <label>
        {{ t('Webhook secret') }}
        <InputText name="webhook_secret" type="password" required autocomplete="off" />
      </label>
    </SettingsDialog>
  </section>
  <section aria-labelledby="github-logo-title">
    <h2 id="github-logo-title">{{ t('Logo for your GitHub App') }}</h2>
    <p>
      {{
        t(
          'Use the runrs-runr logo to make your app easier to recognize on GitHub. The guide shows you where to upload the PNG file.',
        )
      }}
    </p>
    <div class="items">
      <a href="/assets/runrs-runr-github-app.png" download>{{ t('Download runrs-runr logo (PNG)') }}</a>
      <ExternalLink
        href="https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/creating-a-custom-badge-for-your-github-app#creating-a-custom-badge"
      >
        {{ t('Open the GitHub guide') }}
      </ExternalLink>
    </div>
  </section>
</template>
