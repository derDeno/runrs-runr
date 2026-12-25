<script setup lang="ts">
import ActionButton from './ActionButton.vue'
import { t } from './store'
import type { Admin } from './api'
import Icon from './Icon.vue'

defineProps<{ page: Admin }>()
</script>
<template>
  <RouterLink v-if="page.Managed" class="button" to="/admin/configuration?section=github">
    {{ t('Manage GitHub Apps') }}
    <Icon name="arrow" />
  </RouterLink>
  <p>{{ t("Repository selection must match the runner group's access settings in GitHub.") }}</p>
  <article v-for="item in page.Connections" :key="item.id">
    <h3>{{ item.organization }}</h3>
    <p class="items">
      <span>{{ item.App }}</span>
      <span>Installation {{ item.id }}</span>
      <span>{{ t(item.State) }}</span>
      <span v-if="page.Pilot">{{ t(item.Pilot ? 'Pilot enabled' : 'Observe only') }}</span>
    </p>
    <form class="inline" method="post" action="/admin">
      <input type="hidden" name="target" :value="item.id" />
      <ActionButton name="action" value="test connection">{{ t('Test connection') }}</ActionButton>
    </form>
    <form class="inline" method="post" action="/admin">
      <input type="hidden" name="target" :value="item.id" />
      <label>
        {{ t('Access') }}
        <select name="value" :value="item.State">
          <option v-for="status in ['active', 'paused', 'disconnected']" :key="status" :value="status">
            {{ t(status) }}
          </option>
        </select>
      </label>
      <ActionButton name="action" value="connection">{{ t('Save access') }}</ActionButton>
    </form>
    <form v-if="page.Pilot" class="inline" method="post" action="/admin">
      <input type="hidden" name="target" :value="item.id" />
      <input type="hidden" name="value" :value="String(!item.Pilot)" />
      <ActionButton name="action" value="pilot">
        {{ t(item.Pilot ? 'Remove from pilot' : 'Enable pilot') }}
      </ActionButton>
    </form>
    <ul>
      <li v-for="repo in item.Repos" :key="repo.id">
        <form class="inline" method="post" action="/admin">
          <input type="hidden" name="target" :value="item.id" />
          <input type="hidden" name="repo" :value="repo.id" />
          <span>{{ repo.name }}</span>
          <input type="hidden" name="value" :value="String(!repo.Selected)" />
          <ActionButton name="action" value="repository">
            {{ t(repo.Selected ? 'Exclude repository' : 'Select repository') }}
          </ActionButton>
        </form>
      </li>
    </ul>
  </article>
  <section v-if="!page.Connections?.length">{{ t('No installations connected.') }}</section>
</template>
