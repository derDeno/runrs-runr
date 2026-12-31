<script setup lang="ts">
import Button from 'primevue/button'
import Breadcrumb from 'primevue/breadcrumb'
import { computed, nextTick, ref, watch } from 'vue'
import { useController } from './controller'
import { useUI, t } from './store'
import Icon from './Icon.vue'
import ActionButton from './ActionButton.vue'
import SettingsDialog from './SettingsDialog.vue'
import Toast from './Toast.vue'
import Preferences from './Preferences.vue'
import { useRoute } from 'vue-router'

const route = useRoute()
const ui = useUI()
const { failed, connection, version, load, submit } = useController()
const menu = ref(false)
const scheduling = computed(() => !!ui.page?.Pilot && !ui.page.Paused)
const breadcrumbs = computed(() => {
  const page = ui.page
  if (!page?.Parents?.length) return []
  return [
    ...page.Parents.map((link) => ({ label: t(link.Title), url: link.URL })),
    { label: t(page.Title) },
  ]
})
const operations = [
  ['Overview', '/', 'grid'],
  ['Jobs', '/jobs', 'jobs'],
  ['Assignments', '/assignments', 'play'],
  ['Hosts', '/admin/hosts', 'server'],
  ['Runners', '/runners', 'terminal'],
  ['Audit log', '/admin/audit', 'history'],
]
const navigation = operations.map(([Title, URL, Icon]) => ({ Title, URL, Icon }))
function follow(event: MouseEvent, href: string, navigate: (event: MouseEvent) => void) {
  if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || event.button !== 0) return
  menu.value = false
  if (href === route.fullPath) {
    event.preventDefault()
    if (ui.page?.Title === 'Create a GitHub App') void load()
  } else navigate(event)
}
function active(title: string) {
  const current = ui.page?.Title
  return (
    current === title ||
    (title === 'Assignments' && current === 'Assignment history') ||
    (title === 'GitHub Apps' && current === 'Create a GitHub App')
  )
}
watch(version, () => (menu.value = false))
async function skipToContent() {
  menu.value = false
  await nextTick()
  document.getElementById('content')?.focus()
}
function closeMenu() {
  if (!menu.value) return
  menu.value = false
  document.getElementById('menu')?.focus()
}
function acceptConfirmation(close: () => void) {
  ui.confirmation?.accept()
  close()
}
</script>
<template>
  <Toast />
  <div
    @submit="submit"
    @keydown.esc="closeMenu"
    @keydown.alt.n.exact="ui.notice = undefined"
    :aria-busy="ui.busy"
  >
    <main v-if="failed" class="load-error" role="alert">
      <Icon name="warning" />
      <h1>{{ t('Could not load controller data.') }}</h1>
      <p v-if="failed !== 'Could not load controller data.'">{{ t(failed) }}</p>
      <div class="items">
        <Button @click="load">
          <Icon name="history" />
          {{ t('Retry') }}
        </Button>
        <RouterLink v-if="route.path !== '/'" class="button secondary" to="/">
          {{ t('Overview') }}
        </RouterLink>
      </div>
    </main>
    <div
      v-else-if="!ui.page"
      role="status"
      class="loading tw:flex tw:min-h-screen tw:items-center tw:justify-center"
    >
      {{ t('Loading…') }}
    </div>
    <RouterView v-else-if="!ui.page.CSRF" :key="version" :page="ui.page" />
    <div v-else class="layout" :class="{ 'menu-open': menu }">
      <a class="skip-link" href="#content" @click.prevent="skipToContent">{{ t('Skip to content') }}</a>
      <header class="bar">
        <Button
          class="plain"
          id="menu"
          aria-controls="sidebar"
          :aria-expanded="menu"
          :aria-label="t('Menu')"
          @click="menu = !menu"
        >
          <Icon :name="menu ? 'close' : 'menu'" />
        </Button>
        <RouterLink to="/" aria-label="runrs-runr">
          <span class="brand">
            <img src="/assets/mark.svg" alt="" width="34" height="34" />
            <span>runrs-runr</span>
          </span>
        </RouterLink>
        <div class="toolbar">
          <form class="fields" method="post" action="/admin">
            <ActionButton
              class="plain scheduling"
              role="switch"
              :aria-checked="scheduling"
              :disabled="!ui.page.Pilot"
              :title="t(!ui.page.Pilot ? 'Observe only' : scheduling ? 'Pause starts' : 'Resume starts')"
              name="action"
              :value="scheduling ? 'pause' : 'resume'"
            >
              {{ t('Scheduling') }}
              <span aria-hidden="true"></span>
            </ActionButton>
          </form>
          <Preferences />
        </div>
      </header>
      <aside id="sidebar">
        <nav :aria-label="t('Menu')">
          <template
            v-for="group in [
              { name: 'Operations', links: navigation },
              {
                name: 'Administration',
                links: [{ Title: 'Settings', URL: '/admin', Icon: 'sliders' }, ...ui.page.Links],
              },
            ]"
            :key="group.name"
          >
            <span>{{ t(group.name) }}</span>
            <RouterLink
              v-for="link in group.links"
              :key="link.URL"
              :to="link.URL"
              custom
              v-slot="{ href, navigate }"
            >
              <a
                :href="href"
                @click="follow($event, href, navigate)"
                :aria-current="active(link.Title) ? 'page' : undefined"
              >
                <Icon :name="link.Icon" />
                {{ t(link.Title) }}
              </a>
            </RouterLink>
          </template>
        </nav>
        <form class="account" method="post" action="/logout">
          <b>A</b>
          <div>
            admin
            <small>Administrator</small>
          </div>
          <Button type="submit" class="plain" :title="t('Sign out')" :aria-label="t('Sign out')">
            <Icon name="logout" />
          </Button>
        </form>
      </aside>
      <main id="content" tabindex="-1">
        <div class="content">
          <Breadcrumb
            v-if="breadcrumbs.length"
            class="breadcrumbs"
            :aria-label="t('Breadcrumb')"
            :model="breadcrumbs"
          >
            <template #item="{ item }">
              <RouterLink v-if="item.url" custom :to="item.url" v-slot="{ href, navigate }">
                <a :href="href" @click="follow($event, href, navigate)">{{ item.label }}</a>
              </RouterLink>
              <span v-else aria-current="page">{{ item.label }}</span>
            </template>
            <template #separator><span class="separator" aria-hidden="true">/</span></template>
          </Breadcrumb>
          <h1 v-if="ui.page.Title !== 'Overview'">{{ t(ui.page.Title) }}</h1>
          <p v-if="connection === 'reconnecting'" class="connection-warning" role="status">
            <Icon name="warning" />
            {{ t('Connection lost. Reconnecting…') }}
          </p>
          <p v-else-if="connection === 'stale'" class="connection-warning" role="status">
            <Icon name="warning" />
            {{ t('Could not update this view. Showing the last available data.') }}
          </p>
          <RouterView :key="version" :page="ui.page" @refresh="load" />
        </div>
      </main>
    </div>
  </div>
  <SettingsDialog
    v-if="ui.confirmation"
    v-slot="{ close }"
    confirmation
    aria-describedby="confirmation-question"
    :title="ui.confirmation.label + (ui.confirmation.subject ? ' (' + ui.confirmation.subject + ')' : '')"
    @close="ui.confirmation = undefined"
  >
    <p id="confirmation-question">{{ ui.confirmation.question }}</p>
    <div class="items">
      <Button :disabled="ui.busy" @click="acceptConfirmation(close)">
        {{ ui.confirmation.label }}
      </Button>
      <Button class="secondary" autofocus @click="close">{{ t('Cancel') }}</Button>
    </div>
  </SettingsDialog>
</template>
