import { defineStore } from 'pinia'
import { ref, watchEffect, shallowRef } from 'vue'
import german from './de.json'
import type { Page } from './api'

// Agents and saved history can still supply the original messages.
const displayMessages = new Map([
  [
    'native toolchain or installation account unavailable',
    'The macOS build tools or the organization’s CI account are unavailable',
  ],
  [
    'managed cache requires a GitHub installation',
    'The managed cache requires a GitHub App installation ID',
  ],
  ['installation is disconnected', 'This organization is disconnected from the GitHub App'],
])

function cookie(name: string) {
  return document.cookie
    .split('; ')
    .find((v) => v.startsWith('rr_' + name + '='))
    ?.split('=')[1]
}

export const useUI = defineStore('ui', () => {
  const language = cookie('lang')
  const lang = ref(
    language === 'de' || (language !== 'en' && navigator.language.startsWith('de')) ? 'de' : 'en',
  )
  const color = cookie('theme')
  const theme = ref(color === 'light' || color === 'dark' ? color : 'auto')
  const page = shallowRef<Page>()
  const now = ref(Date.now())
  const busy = ref(false)
  const confirmation = shallowRef<{
    label: string
    subject: string
    question: string
    accept: () => void
  }>()
  const notice = ref<{ message: string; error: boolean }>()
  const invitation = ref<{ host: string; Invitation: string; Command: string }>()
  const installer = ref<{
    HostName: string
    InstallCommand: string
    Release: string
    ProfileUpdate: boolean
    AgentUpgrade?: boolean
  }>()
  function notify(message: string, error = false) {
    notice.value = { message, error }
  }
  function translate(key: string) {
    key = displayMessages.get(key) ?? key
    if (lang.value !== 'de') return key
    const limit = key.match(/^parallel limit must be between 0 and (\d+)$/)
    if (limit) return german['parallel limit must be between 0 and %d'].replace('%d', limit[1])
    return Object.hasOwn(german, key) ? german[key as keyof typeof german] : key
  }
  watchEffect(() => {
    document.documentElement.lang = lang.value
    document.documentElement.dataset.theme = theme.value
    document.title = page.value ? translate(page.value.Title) + ' (runrs-runr)' : 'runrs-runr'
  })
  function preference(name: string, value: string) {
    document.cookie = 'rr_' + name + '=' + value + '; Path=/; Max-Age=31536000; SameSite=Lax'
    if (cookie(name) !== value) {
      notify('Browser preferences could not be saved.', true)
      return
    }
    if (name === 'lang') lang.value = value
    else theme.value = value
    notify('Settings saved')
  }
  return {
    lang,
    theme,
    preference,
    translate,
    page,
    now,
    busy,
    confirmation,
    notice,
    notify,
    invitation,
    installer,
  }
})
export function t(key: string) {
  return useUI().translate(key)
}
