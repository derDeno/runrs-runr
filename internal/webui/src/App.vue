<script setup lang="ts">
import { ref, watch } from 'vue'
import { useController } from './controller'
import { useUI, t } from './store'
import Icon from './Icon.vue'
import Toast from './Toast.vue'
import Preferences from './Preferences.vue'
import { useRoute } from 'vue-router'

const route = useRoute()
const ui = useUI()
const { failed, offline, version, load, submit } = useController()
const menu = ref(false)
const operations = [
  ['Overview', '/', 'grid'],
  ['Job queue', '/jobs', 'jobs'],
  ['Assignments', '/assignments', 'play'],
  ['Hosts', '/admin/hosts', 'server'],
  ['Agents', '/admin/agents', 'terminal'],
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
watch(menu, (v) => document.documentElement.classList.toggle('menu-open', v))
</script>
<template>
  <Teleport :to="ui.dialog ?? 'body'" :disabled="!ui.dialog">
    <Toast />
  </Teleport>
  <div @submit="submit" @keydown.esc="menu = false" :aria-busy="ui.busy">
    <main v-if="failed" class="content" role="alert">
      <p>{{ t(failed) }}</p>
      <div class="items">
        <button @click="load">{{ t('Retry') }}</button>
        <RouterLink to="/">{{ t('Overview') }}</RouterLink>
      </div>
    </main>
    <div
      v-else-if="!ui.page"
      role="status"
      class="tw:flex tw:min-h-screen tw:items-center tw:justify-center"
    >
      {{ t('Loading…') }}
    </div>
    <RouterView v-else-if="!ui.page.CSRF" :key="version" :page="ui.page" />
    <div v-else class="layout">
      <header class="bar">
        <button
          class="plain"
          id="menu"
          aria-controls="sidebar"
          :aria-expanded="menu"
          :aria-label="t('Menu')"
          @click="menu = !menu"
        >
          <Icon name="menu" />
        </button>
        <RouterLink to="/">
          <span class="brand">
            <img src="/assets/mark.svg" alt="" width="34" height="34" />
            runrs-runr
          </span>
        </RouterLink>
        <Preferences />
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
          <button class="plain" :title="t('Sign out')" :aria-label="t('Sign out')">
            <Icon name="logout" />
          </button>
        </form>
      </aside>
      <main id="content">
        <div class="content">
          <nav v-if="ui.page.Parents?.length" class="breadcrumbs" :aria-label="t('Breadcrumb')">
            <ol>
              <li v-for="link in ui.page.Parents" :key="link.URL">
                <RouterLink custom :to="link.URL" v-slot="{ href, navigate }">
                  <a :href="href" @click="follow($event, href, navigate)">{{ t(link.Title) }}</a>
                </RouterLink>
              </li>
              <li aria-current="page">{{ t(ui.page.Title) }}</li>
            </ol>
          </nav>
          <h1>{{ t(ui.page.Title) }}</h1>
          <p v-if="offline" role="status">{{ t('Connection lost. Reconnecting…') }}</p>
          <RouterView :key="version" :page="ui.page" @refresh="load" />
        </div>
      </main>
    </div>
  </div>
</template>
