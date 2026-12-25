// @vitest-environment jsdom
import { createApp, nextTick, type App as VueApp } from 'vue'
import { createPinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import PrimeVue from 'primevue/config'
import { afterEach, expect, it, vi } from 'vitest'
import App from './App.vue'
import { routes } from './routes'
import { useUI } from './store'

let app: VueApp
let root: HTMLElement
const link = { Title: 'Network', URL: '/admin/configuration', Icon: 'globe' }
const settings = { Title: 'Settings', URL: '/admin' }
const base = { CSRF: 'token', Managed: true, Links: [link], Parents: [settings] }
const get = (selector: string) => root.querySelector<HTMLElement>(selector)!
const json = (data: unknown, status = 200) =>
  new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } })

function expectExternalTarget(selector: string) {
  const element = get(selector)
  expect(element.getAttribute('target')).toBe('_blank')
  expect(element.getAttribute('rel')).toContain('noopener')
  expect(element.querySelector('svg.icon path')).toBeTruthy()
}

async function open(path: string, response: object) {
  const fetch = vi.fn().mockResolvedValue(json(response))
  vi.stubGlobal('fetch', fetch)
  const router = createRouter({ history: createMemoryHistory(), routes })
  await router.push(path)
  root = document.createElement('div')
  document.body.append(root)
  app = createApp(App).use(createPinia()).use(router).use(PrimeVue, { unstyled: true })
  app.mount(root)
  await vi.waitFor(() => expect(get('h1')).toBeTruthy())
  return { fetch, router }
}
afterEach(() => {
  app.unmount()
  root.remove()
  vi.unstubAllGlobals()
  for (const key of ['rr_lang', 'rr_theme']) document.cookie = key + '=; Max-Age=0; Path=/'
})

it('changes language and theme without losing password input', async () => {
  const { fetch } = await open('/setup', {
    Title: 'Create administrator account',
    MinPassword: 6,
    Minutes: 10,
  })
  const password = get('#password') as HTMLInputElement
  expect(password.minLength).toBe(6)
  password.value = 'example'
  get('[data-reveal]').click()
  const ui = useUI()
  ui.preference('theme', 'dark')
  ui.preference('lang', 'de')
  await nextTick()
  expect(password.type).toBe('text')
  expect(document.documentElement.dataset.theme).toBe('dark')
  expect(get('h1').textContent).toBe('Administratorkonto erstellen')
  expect(password.value).toBe('example')
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('uses localized breadcrumbs, one active menu item and a final network save action', async () => {
  const { fetch } = await open('/admin/configuration', {
    ...base,
    Title: 'Network',
    AdminAccess: 'shared',
    Revision: 9,
    Parallel: 1,
  })
  useUI().preference('lang', 'de')
  await nextTick()
  expect(root.querySelectorAll('aside [aria-current=page]')).toHaveLength(1)
  expect(get('.breadcrumbs a').textContent).toBe('Einstellungen')
  expect(get('.breadcrumbs li[aria-current=page]').textContent).toBe('Netzwerk')
  expect(get('#network a')).toBeNull()
  expect(get('#network form').lastElementChild?.getAttribute('value')).toBe('network')
  fetch.mockResolvedValueOnce(json({ Notice: 'Invalid setup form.' }, 400))
  get('button[value=network]').click()
  await vi.waitFor(() => expect(get('[role=alert]')).toBeTruthy())
  const [url, options] = fetch.mock.calls[1]
  expect(url).toBe('/api/admin/configuration')
  expect(Object.fromEntries(options.body)).toMatchObject({
    action: 'network',
    csrf: 'token',
    revision: '9',
    admin_access: 'shared',
  })
})

it('keeps only compatible profiles when switching host platforms', async () => {
  await open('/admin/configuration?section=hosts', { ...base, Title: 'Host setup', Hosts: {}, Host: {} })
  expectExternalTarget('a[href$="/releases"]')
  const form = get('#edit form') as HTMLFormElement
  expect(new FormData(form).getAll('profiles')).toEqual(['general'])
  const platform = get('[name=platform]') as HTMLSelectElement
  platform.value = 'darwin-arm64'
  platform.dispatchEvent(new Event('change'))
  await nextTick()
  expect(new FormData(form).getAll('profiles')).toEqual(['macos'])
  expect(get('[name=docker]').hasAttribute('disabled')).toBe(true)
})

it('requests the install command for the selected host and clears it on navigation', async () => {
  const { fetch, router } = await open('/admin/configuration?section=hosts', {
    ...base,
    Title: 'Host setup',
    Hosts: { linux: { Platform: 'linux-amd64' }, mac: { Platform: 'darwin-arm64' } },
    Host: {},
    Revision: 7,
  })
  useUI().preference('lang', 'de')
  await nextTick()
  const command = 'echo "start"\ncurl https://controller/install.sh'
  fetch.mockResolvedValueOnce(json({ InstallCommand: command, HostName: 'mac', Release: 'v1.2.3' }))
  const button = root.querySelectorAll<HTMLButtonElement>('button[value=installer]')[1]
  expect(button.textContent).toBe('Installationsbefehl erzeugen')
  button.click()
  await vi.waitFor(() => expect(get('#install-mac')).toBeTruthy())
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    name: 'mac',
    action: 'installer',
    csrf: 'token',
    revision: '7',
  })
  expect(get('#install-linux')).toBeNull()
  expect((get('#install-mac') as HTMLTextAreaElement).value).toBe(command)
  expect(get('#hosts').textContent).toContain('Einmalbefehl (v1.2.3)')
  fetch.mockResolvedValueOnce(json({ ...base, Title: 'Network' }))
  await router.push('/admin/configuration')
  await vi.waitFor(() => expect(useUI().installers).toEqual({}))
})

it('displays job names as text, preserves filters on live updates and closes the stream on navigation', async () => {
  const close = vi.fn()
  let source: { onmessage: (e: { data: string }) => void }
  vi.stubGlobal(
    'EventSource',
    class {
      close = close
      onmessage = () => {}
      addEventListener() {}
      constructor() {
        source = this
      }
    },
  )
  const page = { ...base, Title: 'Job queue', Status: 'Queued', Jobs: null }
  const { router, fetch } = await open('/jobs?status=Queued', page)
  const input = get('input[name=organization]') as HTMLInputElement
  input.value = 'sample'
  input.dispatchEvent(new Event('input'))
  const job = { Name: 'Build <demo>', URL: 'https://github.com/', State: 'Queued', Waiting: {} }
  source!.onmessage({ data: JSON.stringify({ ...page, Jobs: [job] }) })
  await nextTick()
  expect(input.value).toBe('sample')
  expect(get('tbody a').textContent).toBe('Build <demo>')
  expectExternalTarget('tbody a')
  expect(get('demo')).toBeNull()
  fetch.mockResolvedValueOnce(json({ ...base, Title: 'Appearance' }))
  await router.push('/admin/appearance')
  await vi.waitFor(() => expect(get('h1')?.textContent).toBe('Appearance'))
  expect(close).toHaveBeenCalled()
})

it('shows the logo download and guide in a separate card below the GitHub App settings', async () => {
  await open('/admin/configuration?section=github', {
    ...base,
    Title: 'GitHub Apps',
    SelectedInstallation: { ID: 0 },
  })
  const card = get('#github + section')
  expect(card.querySelector('h2')?.textContent).toBe('Logo for your GitHub App')
  expect(card.querySelector('a[download]')?.getAttribute('href')).toBe('/assets/runrs-runr-github-app.png')
  expect(card.querySelector('a[download]')?.hasAttribute('target')).toBe(false)
  expectExternalTarget('#github + section a[href^="https://docs.github.com/"]')
  useUI().preference('lang', 'de')
  await nextTick()
  expect(card.querySelector('a[target="_blank"]')?.getAttribute('title')).toBe('Öffnet sich in einem neuen Tab')
  expect(card.querySelector('h2')?.textContent).toBe('Logo für deine GitHub App')
  expect(card.querySelector('p')?.textContent).toContain('PNG-Datei hochlädst')
})

it('opens GitHub registration in a new tab and keeps internal navigation in place', async () => {
  await open('/admin/configuration?section=github', {
    ...base,
    Title: 'Create a GitHub App',
    Manifest: '{}',
    Target: 'https://github.com/settings/apps/new',
  })
  expectExternalTarget('form[action^="https://github.com/"]')
  expect(get('a[href="/admin/configuration?section=github"]').hasAttribute('target')).toBe(false)
})

it('posts repeated repository IDs with the correct GitHub installation', async () => {
  const { fetch } = await open('/admin/configuration?app=ci&installation=42', {
    ...base,
    Title: 'GitHub Apps',
    Revision: 3,
    SelectedApp: 'ci',
    SelectedInstallation: { ID: 42, Organization: 'acme' },
    Repositories: [
      { id: 12, name: 'one' },
      { id: 13, name: 'two' },
    ],
    Apps: [{ Name: 'ci', Slug: 'ci', Installations: [{ id: 42, organization: 'acme', repositories: [] }] }],
  })
  expectExternalTarget('a[href="https://github.com/apps/ci/installations/new"]')
  fetch.mockResolvedValueOnce(json({ Notice: 'Rejected' }, 400))
  for (const item of root.querySelectorAll<HTMLInputElement>('input[name=repositories]')) item.click()
  get('button[value=connect]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  const body = fetch.mock.calls[1][1].body as URLSearchParams
  expect(body.getAll('repositories')).toEqual(['12', '13'])
  expect(body.get('installation')).toBe('42')
  expect(body.get('csrf')).toBe('token')
})

it('preserves the sign-in form on failure and avoids a page reload on success', async () => {
  const { fetch, router } = await open('/login', { Title: 'Sign in' })
  const form = get('form')
  const password = get('#password') as HTMLInputElement
  password.value = 'test-password'
  fetch.mockResolvedValueOnce(json({ Title: 'Sign in', Notice: 'Login failed' }, 401))
  get('button[type=submit]').click()
  await vi.waitFor(() => expect(get('[role=alert]')?.textContent).toBe('Login failed'))
  expect(get('form')).toBe(form)
  fetch.mockResolvedValueOnce(json({ Redirect: '/admin' }))
  fetch.mockResolvedValueOnce(json({ ...base, Title: 'Settings', ControllerBuild: { version: 'test' } }))
  get('button[type=submit]').click()
  await vi.waitFor(() => expect(get('code')?.textContent).toBe('test'))
  expect(router.currentRoute.value.path).toBe('/admin')
  expect(fetch.mock.calls[1][0]).toBe('/api/login')
})
