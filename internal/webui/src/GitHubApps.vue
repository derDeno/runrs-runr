<script setup lang="ts">
import ActionButton from './ActionButton.vue'
import ExternalLink from './ExternalLink.vue'
import { t } from './store'
import type { Config } from './api'

const { page } = defineProps<{ page: Config }>()
</script>
<template>
  <section id="github">
    <h2>{{ t('GitHub Apps and organizations') }}</h2>
    <ul v-if="page.Apps?.length">
      <li v-for="app in page.Apps" :key="app.Name">
        <h3>{{ app.Name }}</h3>
        <div class="items">
          <ExternalLink :href="'https://github.com/apps/' + app.Slug + '/installations/new'">
            {{ t('Install on GitHub') }}
          </ExternalLink>
          <RouterLink :to="{ path: '/admin/configuration', query: { app: app.Name }, hash: '#github' }">
            {{ t('Choose organization') }}
          </RouterLink>
        </div>
        <p v-if="app.HookURL">
          Webhook URL
          <code>{{ app.HookURL }}</code>
        </p>
        <p v-for="install in app.Installations" :key="install.id" class="items">
          <strong>{{ install.organization }}</strong>
          <span>{{ page.Groups?.[install.id] }}</span>
          <span>{{ install.repositories?.length ?? 0 }} {{ t('selected repositories') }}</span>
        </p>
        <form class="inline" method="post" action="/admin/configuration">
          <input type="hidden" name="app" :value="app.Name" />
          <ActionButton
            name="action"
            value="remove-app"
            :data-confirm="t('Remove this GitHub App and its installations from the controller?')"
          >
            {{ t('Remove from controller') }}
          </ActionButton>
        </form>
      </li>
    </ul>
    <template v-if="page.SelectedApp">
      <form v-if="page.Installations?.length" method="get" action="/admin/configuration">
        <input type="hidden" name="app" :value="page.SelectedApp" />
        <label>
          {{ t('GitHub organization') }}
          <select name="installation" required>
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
        <button>{{ t('Load repositories and runner groups') }}</button>
      </form>
      <p v-else>
        {{ t('Install this App in the GitHub organization, then choose the organization again.') }}
      </p>
    </template>
    <form v-if="page.SelectedInstallation.ID" method="post" action="/admin/configuration">
      <input type="hidden" name="app" :value="page.SelectedApp" />
      <input type="hidden" name="installation" :value="page.SelectedInstallation.ID" />
      <fieldset>
        <legend>{{ t('Private repositories for') }} {{ page.SelectedInstallation.Organization }}</legend>
        <label v-for="repo in page.Repositories" :key="repo.id" class="check">
          <input type="checkbox" name="repositories" :value="repo.id" />
          {{ repo.name }}
        </label>
        <p v-if="!page.Repositories?.length">
          {{ t('Give the App access to a private repository from its installation settings on GitHub.') }}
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
          <input name="group_name" value="runrs-runr" pattern="[a-z0-9][a-z0-9\-]{0,47}" />
        </label>
      </div>
      <ActionButton name="action" value="connect">
        {{ t('Save organization and runner group') }}
      </ActionButton>
    </form>
    <details :open="!page.Apps?.length">
      <summary>{{ t('Create a GitHub App') }}</summary>
      <form method="post" action="/admin/configuration">
        <div class="grid">
          <label>
            {{ t('App name') }}
            <input name="name" required pattern="[a-z0-9][a-z0-9\-]{0,47}" placeholder="runrs-runr-ci" />
          </label>
          <label>
            {{ t('Owning organization, optional') }}
            <input
              name="owner"
              pattern="[a-z0-9][a-z0-9\-]{0,47}"
              :placeholder="t('Leave empty for your GitHub account')"
            />
          </label>
        </div>
        <label class="check">
          <input type="checkbox" name="multi_org" value="true" />
          {{ t('Allow installation in other organizations') }}
        </label>
        <ActionButton name="action" value="manifest">{{ t('Prepare GitHub registration') }}</ActionButton>
      </form>
    </details>
    <details>
      <summary>{{ t('Import an existing GitHub App') }}</summary>
      <p>
        {{
          t(
            'Use the same app name when replacing its credentials. The app needs Actions read, organization Self-hosted runners write, and the Workflow job webhook subscription.',
          )
        }}
      </p>
      <form method="post" action="/admin/configuration">
        <div class="grid">
          <label>
            {{ t('Local app name') }}
            <input name="name" required pattern="[a-z0-9][a-z0-9\-]{0,47}" />
          </label>
          <label>
            GitHub Client ID
            <input name="client_id" required />
          </label>
        </div>
        <label>
          {{ t('Private key (PEM)') }}
          <textarea name="private_key" rows="4" required spellcheck="false"></textarea>
        </label>
        <label>
          {{ t('Webhook secret') }}
          <input name="webhook_secret" type="password" required autocomplete="off" />
        </label>
        <ActionButton name="action" value="app">{{ t('Verify and save App') }}</ActionButton>
      </form>
    </details>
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
