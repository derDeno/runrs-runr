// @vitest-environment jsdom
import { nextTick, type App as VueApp } from 'vue'
import { createMemoryHistory } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { createControllerApp } from './createApp'
import { useUI } from './store'

let app: VueApp
let root: HTMLElement
const link = { Title: 'Network', URL: '/admin/configuration', Icon: 'globe' }
const settings = { Title: 'Settings', URL: '/admin' }
const base = {
  CSRF: 'token',
  Managed: true,
  Links: [link],
  Parents: [settings],
  LinuxProfiles: {
    linux: { AMD64Only: false, Sudo: false, Docker: false },
    'linux-setup': { AMD64Only: false, Sudo: true, Docker: false },
    'linux-docker': { AMD64Only: false, Sudo: true, Docker: true },
    general: { AMD64Only: false, Sudo: true, Docker: true },
    android: { AMD64Only: true, Sudo: false, Docker: false },
  },
}
const get = (selector: string) => root.querySelector<HTMLElement>(selector)!
const json = (data: unknown, status = 200) =>
  new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } })

function clickEditButton(label = 'Edit') {
  const button = get(`tbody button[aria-label="${label}"]`)
  expect(button.title).toBe(label)
  expect(button.textContent?.trim()).toBe('')
  expect(button.querySelector('svg.icon path')).toBeTruthy()
  button.click()
}

function expectExternalTarget(selector: string) {
  const element = get(selector)
  expect(element.getAttribute('target')).toBe('_blank')
  expect(element.getAttribute('rel')).toContain('noopener')
  expect(element.querySelector('svg.icon path')).toBeTruthy()
}

async function open(path: string, response: object) {
  const fetch = vi.fn().mockResolvedValue(json(response))
  vi.stubGlobal('fetch', fetch)
  const controller = createControllerApp(createMemoryHistory())
  const { router } = controller
  await router.push(path)
  root = document.createElement('div')
  document.body.append(root)
  app = controller.app
  app.mount(root)
  await vi.waitFor(() => expect(get('h1')).toBeTruthy())
  return { fetch, router }
}
afterEach(() => {
  app.unmount()
  vi.useRealTimers()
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
  password.dispatchEvent(new Event('input'))
  get('[data-reveal]').click()
  const ui = useUI()
  ui.preference('theme', 'dark')
  ui.preference('lang', 'de')
  await nextTick()
  expect(password.type).toBe('text')
  expect(document.activeElement).toBe(get('[data-reveal]'))
  expect(get('[data-reveal]').getAttribute('aria-pressed')).toBe('true')
  expect(get('[data-reveal]').getAttribute('aria-label')).toBe('Passwort anzeigen')
  expect((get('#confirmation') as HTMLInputElement).type).toBe('password')
  expect(document.documentElement.dataset.theme).toBe('dark')
  expect(get('h1').textContent).toBe('Administratorkonto erstellen')
  expect(password.value).toBe('example')
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('labels the host dialog, focuses the name and restores focus on Escape', async () => {
  await open('/admin/configuration?section=hosts', { ...base, Title: 'Host setup', Hosts: {} })
  const trigger = get('#hosts button[aria-haspopup=dialog]')
  trigger.focus()
  trigger.click()
  await nextTick()
  const dialog = get('[role=dialog][aria-modal=true]')
  expect(dialog.getAttribute('aria-labelledby')).toBe(dialog.querySelector('h2')?.id)
  expect(document.activeElement).toBe(get('#edit input[name=name]'))
  useUI().notify('Settings saved')
  await nextTick()
  expect(get('#notification button').getAttribute('aria-keyshortcuts')).toBe('Alt+N')
  document.activeElement!.dispatchEvent(
    new KeyboardEvent('keydown', { key: 'n', altKey: true, bubbles: true }),
  )
  await nextTick()
  expect(get('#notification')).toBeNull()
  expect(document.activeElement).toBe(get('#edit input[name=name]'))
  document.dispatchEvent(new KeyboardEvent('keydown', { code: 'Escape' }))
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
  expect(document.activeElement).toBe(trigger)
})

it('pauses notification expiry during keyboard interaction and dismisses the active message', async () => {
  await open('/login', { Title: 'Sign in' })
  vi.useFakeTimers()
  const ui = useUI()
  ui.notify('Settings saved')
  await nextTick()
  const dismiss = get('[role=status] button[aria-label="Dismiss notification"]')
  dismiss.focus()
  await vi.advanceTimersByTimeAsync(7000)
  expect(get('[role=status]')).toBeTruthy()
  dismiss.blur()
  await vi.advanceTimersByTimeAsync(6000)
  expect(get('[role=status]')).toBeNull()
  ui.notify('Rejected', true)
  await nextTick()
  expect(get('[role=alert]').getAttribute('aria-live')).toBe('assertive')
  get('[role=alert] button').click()
  await nextTick()
  expect(get('[role=alert]')).toBeNull()
  expect(ui.notice).toBeUndefined()
})

it('submits the current filter values through the router and signs out via POST', async () => {
  mockLiveUpdates()
  const page = { ...base, Title: 'Jobs', Status: 'Queued', Jobs: [] }
  const { fetch, router } = await open('/jobs', page)
  const organization = get('input[name=organization]') as HTMLInputElement
  organization.value = 'acme'
  organization.dispatchEvent(new Event('input'))
  fetch.mockResolvedValueOnce(json({ ...page, Organization: 'acme' }))
  get('.filters button[type=submit]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(router.currentRoute.value.query).toMatchObject({ organization: 'acme', status: 'Queued' })
  fetch.mockResolvedValueOnce(json({ Redirect: '/login' }))
  fetch.mockResolvedValueOnce(json({ Title: 'Sign in' }))
  get('.account button[type=submit]').click()
  await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/login'))
  expect(fetch.mock.calls[2][0]).toBe('/api/logout')
  expect(fetch.mock.calls[2][1].method).toBe('POST')
  expect(fetch.mock.calls[2][1].body.get('csrf')).toBe('token')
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
  expect(get('.breadcrumbs [aria-current=page]').textContent).toBe('Netzwerk')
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
  expect(get('#hosts tbody').textContent).toContain('No hosts configured.')
  expect(get('[role=dialog]')).toBeNull()
  get('#hosts button[aria-haspopup=dialog]').click()
  await nextTick()
  const form = get('#edit form') as HTMLFormElement
  expect(new FormData(form).getAll('profiles')).toEqual(['linux'])
  expect(get('[name=docker]')).toBeNull()
  expect(form.textContent).toContain('private Docker daemon')
  const platform = get('[name=platform]') as HTMLSelectElement
  expect(form.textContent).not.toContain('Only allow trusted workflows')
  platform.value = 'linux-arm64'
  platform.dispatchEvent(new Event('change'))
  await nextTick()
  expect((get('[name=profiles][value=android]') as HTMLInputElement).disabled).toBe(true)
  get('[name=profiles][value=linux-setup]').click()
  get('[name=profiles][value=linux-docker]').click()
  await nextTick()
  expect(new FormData(form).getAll('profiles')).toEqual(['linux', 'linux-setup', 'linux-docker'])
  expect(form.textContent).toContain('Only allow trusted workflows')
  platform.value = 'darwin-arm64'
  platform.dispatchEvent(new Event('change'))
  await nextTick()
  expect(new FormData(form).getAll('profiles')).toEqual(['macos'])
  expect(new FormData(form).has('host_parallel')).toBe(false)
  expect(form.textContent).not.toContain('Only allow trusted workflows')
})

it('saves total and per-profile limits without silently raising shared budgets', async () => {
  const { fetch } = await open('/admin/configuration?section=hosts', {
    ...base,
    Title: 'Host setup',
    Hosts: { lab: { Platform: 'linux-amd64', Profiles: ['general'], Parallel: 0 } },
    Profiles: { general: { parallel: 1 }, android: { parallel: 1 } },
    Parallel: 1,
  })
  expect(get('td[data-label="Runner slots"]').textContent).toBe('1')
  clickEditButton('Edit host')
  await nextTick()
  const slots = get('[name=host_parallel]') as HTMLInputElement
  expect(slots.placeholder).toBe('Default (1)')
  get('[name=profiles][value=android]').click()
  slots.value = '3'
  slots.dispatchEvent(new Event('input'))
  await nextTick()
  const general = get('[name=slots_general]') as HTMLInputElement
  expect(general.max).toBe('3')
  general.value = '2'
  general.dispatchEvent(new Event('input'))
  await nextTick()
  expect((get('[name=raise_general]') as HTMLInputElement).checked).toBe(false)
  get('[name=raise_general]').click()
  fetch.mockResolvedValueOnce(json({ Notice: 'Settings saved' }))
  get('button[value=host]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  const body = fetch.mock.calls[1][1].body
  expect(body.get('name')).toBe('lab')
  expect(body.getAll('profiles')).toEqual(['general', 'android'])
  expect(body.get('host_parallel')).toBe('3')
  expect(body.get('slots_general')).toBe('2')
  expect(body.get('slots_android')).toBe('1')
  expect(body.get('raise_general')).toBe('true')
})

it('preserves host input and shows submission errors outside the dialog', async () => {
  const { fetch } = await open('/admin/configuration?section=hosts', {
    ...base,
    Title: 'Host setup',
    Hosts: { lab: { Platform: 'linux-arm64', Profiles: ['linux'] } },
    Revision: 8,
  })
  expect(get('#hosts tbody tr').textContent).toContain('lab')
  clickEditButton('Edit host')
  await nextTick()
  expect(get('[role=dialog] [name=name]').hasAttribute('readonly')).toBe(true)
  expect(Object.fromEntries(new FormData(get('[role=dialog] form') as HTMLFormElement))).toMatchObject({
    name: 'lab',
    platform: 'linux-arm64',
    profiles: 'linux',
  })
  get('[role=dialog] button.secondary').click()
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
  get('#hosts .row button').click()
  await nextTick()
  const name = get('[role=dialog] [name=name]') as HTMLInputElement
  expect(name.value).toBe('')
  name.value = 'lab'
  name.dispatchEvent(new Event('input'))
  expect(name.validity.customError).toBe(true)
  name.value = 'new-host'
  name.dispatchEvent(new Event('input'))
  fetch.mockResolvedValueOnce(json({ Notice: 'Rejected' }, 400))
  get('button[value=host]').click()
  await vi.waitFor(() => expect(get('#notification[role=alert]')?.textContent).toBe('Rejected'))
  expect(get('[role=dialog] #notification')).toBeNull()
  get('#notification button').click()
  await nextTick()
  expect(get('#notification')).toBeNull()
  expect(get('[role=dialog] [name=name]')).toBe(name)
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    name: 'new-host',
    platform: 'linux-amd64',
    profiles: 'linux',
    action: 'host',
    revision: '8',
    csrf: 'token',
  })
  expect(name.value).toBe('new-host')
  fetch.mockResolvedValueOnce(json({ Redirect: '/admin/configuration?section=hosts&notice=saved' }))
  fetch.mockResolvedValueOnce(
    json({
      ...base,
      Title: 'Host setup',
      Hosts: { 'new-host': { Platform: 'linux-amd64' } },
      Notice: 'Settings saved',
    }),
  )
  get('button[value=host]').click()
  await vi.waitFor(() => expect(get('#hosts tbody')?.textContent).toContain('new-host'))
  expect(get('[role=dialog]')).toBeNull()
  expect(get('[role=status]').textContent).toBe('Settings saved')
})

it('shows and copies the selected host’s full install command in a dialog and clears it on close or navigation', async () => {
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
  const [linux, button] = root.querySelectorAll<HTMLButtonElement>('button[value=installer]')
  expect(button.textContent?.trim()).toBe('')
  expect(button.querySelector('svg.icon path')).toBeTruthy()
  expect(button.title).toBe('Installationsbefehl erzeugen')
  expect(button.getAttribute('aria-label')).toBe(button.title)
  button.click()
  await vi.waitFor(() => expect(get('[role=dialog] code')?.textContent).toBe(command))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    name: 'mac',
    action: 'installer',
    csrf: 'token',
    revision: '7',
  })
  expect(get('table').textContent).not.toContain(command)
  expect(get('[role=dialog] h2').textContent).toBe('Installationsbefehl (mac)')
  expect(get('[role=dialog] a').getAttribute('href')).toBe('/admin/hosts')
  expect(get('[role=dialog]').textContent).toContain('Einmalbefehl (v1.2.3)')
  expect(get('[role=dialog]').textContent).toContain('Xcode')
  expect(get('[role=dialog]').textContent).toContain('root oder einem Administrator')
  const writeText = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  get('[role=dialog] button[aria-label="Befehl kopieren"]').click()
  await vi.waitFor(() => expect(get('#notification[role=status]')?.textContent).toBe('Befehl kopiert.'))
  expect(writeText).toHaveBeenCalledWith(command)
  const notice = get('#notification')
  expect(notice.closest('[role=dialog]')).toBeNull()
  get('[role=dialog] button.plain').click()
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
  expect(useUI().installer).toBeUndefined()
  expect(get('#notification')).toBe(notice)

  fetch.mockResolvedValueOnce(
    json({ InstallCommand: 'linux-command', HostName: 'linux', Release: 'v1.2.3' }),
  )
  linux.click()
  await vi.waitFor(() => expect(get('[role=dialog] code')?.textContent).toBe('linux-command'))
  expect(get('[role=dialog]').textContent).not.toContain('Xcode')
  fetch.mockResolvedValueOnce(json({ ...base, Title: 'Network' }))
  await router.push('/admin/configuration')
  await vi.waitFor(() => expect(useUI().installer).toBeUndefined())
})

it('offers the one-time Mac upgrade in Host setup until the agent supports remote updates', async () => {
  const { fetch } = await open('/admin/configuration?section=hosts', {
    ...base,
    Title: 'Host setup',
    Hosts: { lab: { Platform: 'darwin-arm64' }, current: { Platform: 'darwin-arm64' } },
    AgentActions: { lab: 'upgrade', current: 'update' },
    Revision: 7,
  })
  expect(get('button[value=bundle]')).toBeNull()
  expect(get('tbody a[aria-label="Update agent in Hosts"]').getAttribute('href')).toBe('/admin/hosts')
  expect(get('button[value=installer]')).toBeNull()
  const button = get('button[value="upgrade agent"]')
  expect(button.title).toBe('Generate upgrade command')
  fetch.mockResolvedValueOnce(
    json({ InstallCommand: 'upgrade-mac', HostName: 'lab', Release: 'v1.2.3', AgentUpgrade: true }),
  )
  button.click()
  await vi.waitFor(() => expect(get('[role=dialog] code')?.textContent).toBe('upgrade-mac'))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    name: 'lab',
    action: 'upgrade agent',
    revision: '7',
    csrf: 'token',
  })
  expect(get('[role=dialog] h2').textContent).toBe('Upgrade agent (lab)')
  expect(get('[role=dialog]').textContent).not.toMatch(/Flutter|Xcode|approval/)
  expect(get('[role=dialog] a').getAttribute('href')).toBe('/admin/hosts')
  useUI().preference('lang', 'de')
  await nextTick()
  expect(button.title).toBe('Upgrade-Befehl erzeugen')
  expect(get('[role=dialog] h2').textContent).toBe('Agent für Remote-Updates einrichten (lab)')
})

it('offers a separate agent upgrade before applying Linux profiles in Host setup', async () => {
  const { fetch } = await open('/admin/configuration?section=hosts', {
    ...base,
    Title: 'Host setup',
    Hosts: { lab: { Platform: 'linux-amd64', Profiles: ['general', 'android'] } },
    AgentActions: { lab: 'upgrade' },
    Revision: 7,
  })
  expect(get('button[value=bundle]')).toBeNull()
  expect(get('button[value=installer]').title).toBe('Update runner profiles')
  const button = get('button[value="upgrade agent"]')
  expect(button.title).toBe('Generate upgrade command')
  fetch.mockResolvedValueOnce(
    json({ InstallCommand: 'upgrade-linux', HostName: 'lab', Release: 'v1.2.3', AgentUpgrade: true }),
  )
  button.click()
  await vi.waitFor(() => expect(get('[role=dialog] code')?.textContent).toBe('upgrade-linux'))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    name: 'lab',
    action: 'upgrade agent',
    revision: '7',
    csrf: 'token',
  })
})

it('explains how to apply saved profiles without another host approval', async () => {
  const { fetch } = await open('/admin/configuration?section=hosts', {
    ...base,
    Title: 'Host setup',
    Hosts: { lab: { Platform: 'linux-amd64', Profiles: ['general', 'android'] } },
    AgentActions: { lab: 'update' },
  })
  expect(get('tbody a[aria-label="Update agent in Hosts"]').getAttribute('href')).toBe('/admin/hosts')
  expect(get('button[value="upgrade agent"]')).toBeNull()
  expect(get('button[value=installer]').title).toBe('Update runner profiles')
  useUI().preference('lang', 'de')
  fetch.mockResolvedValueOnce(
    json({ InstallCommand: 'update-lab', HostName: 'lab', Release: '', ProfileUpdate: true }),
  )
  get('button[value=installer]').click()
  await vi.waitFor(() => expect(get('[role=dialog] code')?.textContent).toBe('update-lab'))
  expect(get('[role=dialog] h2').textContent).toBe('Runner-Profile aktualisieren (lab)')
  expect(get('[role=dialog]').textContent).toContain('startet den Agenten neu')
  expect(get('[role=dialog]').textContent).not.toContain('Einmalbefehl ()')
  expect(get('[role=dialog] a').textContent).toBe('Profile unter „Hosts“ prüfen')
})

function mockLiveUpdates() {
  const close = vi.fn()
  let source: { onmessage: (e: { data: string }) => void; onopen: () => void; onerror: () => void }
  vi.stubGlobal(
    'EventSource',
    class {
      static CLOSED = 2
      readyState = 0
      close = close
      onopen = () => {}
      onerror = () => {}
      onmessage = () => {}
      addEventListener() {}
      constructor() {
        source = this
      }
    },
  )
  return {
    close,
    connected: () => source.onopen(),
    disconnect: () => source.onerror(),
    invalid: () => source.onmessage({ data: '{' }),
    update: (page: object) => source.onmessage({ data: JSON.stringify(page) }),
  }
}

it('toggles new starts in place and keeps the last confirmed state on errors', async () => {
  const stream = mockLiveUpdates()
  const page = { ...base, Title: 'Jobs', Pilot: true, Paused: false, Status: 'Queued' }
  const { fetch, router } = await open('/jobs?status=Queued', page)
  const toggle = get('header [role=switch]')
  expect(toggle.textContent?.trim()).toBe('Scheduling')
  expect(toggle.getAttribute('aria-checked')).toBe('true')
  expect(get('a[href="/admin/scheduling"]')).toBeNull()
  const filter = get('input[name=organization]') as HTMLInputElement
  filter.value = 'draft'
  filter.dispatchEvent(new Event('input'))
  fetch.mockResolvedValueOnce(json({ Paused: true }))
  toggle.click()
  await vi.waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('false'))
  expect(fetch.mock.calls[1][0]).toBe('/api/admin')
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toEqual({ action: 'pause', csrf: 'token' })
  expect(router.currentRoute.value.fullPath).toBe('/jobs?status=Queued')
  expect(get('input[name=organization]')).toBe(filter)
  expect(filter.value).toBe('draft')
  useUI().preference('lang', 'de')
  await nextTick()
  expect(toggle.textContent?.trim()).toBe('Jobplanung')
  expect(toggle.title).toBe('Starts fortsetzen')
  fetch.mockResolvedValueOnce(json({ Notice: 'Rejected' }, 400))
  toggle.click()
  await vi.waitFor(() => expect(get('[role=alert]')?.textContent).toBe('Rejected'))
  expect(toggle.getAttribute('aria-checked')).toBe('false')
  fetch.mockResolvedValueOnce(json({ Paused: false }))
  toggle.click()
  await vi.waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('true'))
  expect(get('#notification')).toBeNull()
  expect(fetch.mock.calls[3][1].body.get('action')).toBe('resume')
  stream.update({ ...page, Paused: true })
  await nextTick()
  expect(toggle.getAttribute('aria-checked')).toBe('false')
})

it('disables the scheduling switch in observe-only mode', async () => {
  const { fetch } = await open('/admin/appearance', { ...base, Title: 'Appearance', Pilot: false })
  const toggle = get('header [role=switch]') as HTMLButtonElement
  expect(toggle.getAttribute('aria-checked')).toBe('false')
  expect(toggle.disabled).toBe(true)
  toggle.click()
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('keeps live updates without a top bar badge and warns during interruptions', async () => {
  const stream = mockLiveUpdates()
  const page = { ...base, Title: 'Overview', Running: 2 }
  const { fetch, router } = await open('/', page)
  expect(get('header').textContent).not.toContain('Connecting')
  stream.connected()
  await nextTick()
  expect(get('header').textContent).not.toContain('Live')
  stream.disconnect()
  await nextTick()
  expect(get('main [role=status]').textContent).toContain('Connection lost')
  stream.invalid()
  await nextTick()
  expect(get('main [role=status]').textContent).toContain('Could not update this view')
  expect(get('.metrics a:nth-child(2) strong').textContent).toBe('2')
  stream.update({ ...page, Running: 3 })
  await nextTick()
  expect(get('main [role=status]')).toBeNull()
  expect(get('.metrics a:nth-child(2) strong').textContent).toBe('3')
  fetch.mockResolvedValueOnce(json({ ...base, Title: 'Appearance' }))
  await router.push('/admin/appearance')
  await vi.waitFor(() => expect(get('h1')?.textContent).toBe('Appearance'))
  stream.connected()
  await nextTick()
  expect(get('header').textContent).not.toContain('Live')
})

it('keeps entered filters through collapse, language changes and live updates', async () => {
  const { update } = mockLiveUpdates()
  const page = { ...base, Title: 'Jobs', Status: 'Queued' }
  const { fetch } = await open('/jobs?status=Queued', page)
  const toggle = get('button[aria-controls=filter-fields]')
  expect(toggle.getAttribute('aria-expanded')).toBe('false')
  toggle.click()
  await nextTick()
  expect(toggle.getAttribute('aria-expanded')).toBe('true')
  const host = get('input[name=host]') as HTMLInputElement
  host.value = 'linux-02'
  host.dispatchEvent(new Event('input'))
  toggle.click()
  useUI().preference('lang', 'de')
  update(page)
  await nextTick()
  expect(toggle.getAttribute('aria-expanded')).toBe('false')
  expect(toggle.textContent).toContain('Filter')
  expect(toggle.querySelector('.tag')?.textContent).toBe('1')
  expect(host.value).toBe('linux-02')
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('returns keyboard focus from the menu and lets users skip to the main content', async () => {
  await open('/admin/appearance', { ...base, Title: 'Appearance' })
  const menu = get('#menu')
  menu.click()
  await nextTick()
  expect(menu.getAttribute('aria-expanded')).toBe('true')
  get('aside a').dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
  await nextTick()
  expect(document.activeElement).toBe(menu)
  expect(menu.getAttribute('aria-expanded')).toBe('false')
  get('.skip-link').click()
  await nextTick()
  expect(document.activeElement).toBe(get('main'))
})

it('recovers from a failed load without reloading the browser', async () => {
  const { fetch } = await open('/admin/appearance', { Notice: 'Service unavailable' })
  expect(get('main[role=alert]').textContent).toContain('Service unavailable')
  fetch.mockResolvedValueOnce(json({ ...base, Title: 'Appearance' }))
  get('main button').click()
  await vi.waitFor(() => expect(get('h1')?.textContent).toBe('Appearance'))
  expect(get('main[role=alert]')).toBeNull()
})

it('creates an invitation in a dialog and keeps the code available across live updates until closed', async () => {
  const { update } = mockLiveUpdates()
  const page = { ...base, Title: 'Hosts', HasHosts: true, Hosts: null }
  const { fetch } = await open('/admin/hosts', page)
  expect(get('tbody').textContent).toContain('No hosts registered.')
  expect(get('[role=dialog]')).toBeNull()
  get('.row button').click()
  await nextTick()
  const input = get('[role=dialog] [name=target]') as HTMLInputElement
  input.value = 'worker-01'
  input.dispatchEvent(new Event('input'))
  update(page)
  await nextTick()
  expect(get('[role=dialog] [name=target]')).toBe(input)
  fetch.mockResolvedValueOnce(json({ Notice: 'Rejected' }, 400))
  get('button[value=invite]').click()
  await vi.waitFor(() => expect(get('#notification[role=alert]')?.textContent).toBe('Rejected'))
  expect(input.value).toBe('worker-01')
  expect(fetch.mock.calls[1][0]).toBe('/api/admin')
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toEqual({
    action: 'invite',
    target: 'worker-01',
    csrf: 'token',
  })
  fetch.mockResolvedValueOnce(
    json({ Notice: 'Enrollment code created', Invitation: 'test-code', Command: 'run-agent' }),
  )
  get('button[value=invite]').click()
  await vi.waitFor(() => expect(get('[role=dialog] code')?.textContent).toBe('test-code'))
  update({ ...page, Hosts: [{ name: 'worker-01', enrollment: 'invited' }] })
  await nextTick()
  expect(get('tbody').textContent).toContain('worker-01')
  expect(get('[role=dialog] h2').textContent).toContain('worker-01')
  expect(get('[role=dialog] code').textContent).toBe('test-code')
  expect(get('[role=dialog]').textContent).toContain('run-agent')
  expect(get('button[value=invite]')).toBeNull()
  document.dispatchEvent(new KeyboardEvent('keydown', { code: 'Escape' }))
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
  expect(useUI().invitation).toBeUndefined()
})

it('reinvites an expired host and offers approval only after a fresh agent request', async () => {
  const { update } = mockLiveUpdates()
  const page = { ...base, Title: 'Hosts', HasHosts: true }
  const expired = { name: 'lab', enrollment: 'expired', key_sha256: 'old-key' }
  const { fetch } = await open('/admin/hosts', { ...page, Hosts: [expired] })
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('tbody button[aria-label="Host freigeben"]')).toBeNull()
  const renew = get('tbody button[aria-haspopup=dialog]')
  expect(renew.textContent).toBe('Erneut einladen')
  renew.click()
  await nextTick()
  const target = get('[role=dialog] [name=target]') as HTMLInputElement
  expect(target.value).toBe('lab')
  expect(target.readOnly).toBe(true)
  fetch.mockResolvedValueOnce(json({ Invitation: 'new-code', Command: 'run-agent' }))
  get('[role=dialog] button[value=invite]').click()
  await vi.waitFor(() => expect(get('[role=dialog] code')?.textContent).toBe('new-code'))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toEqual({
    action: 'invite',
    target: 'lab',
    csrf: 'token',
  })
  expect(get('[role=dialog]').textContent).toContain('/etc/runrs-runr/enrollment.code')
  expect(get('[role=dialog]').textContent).toContain('systemctl restart')
  expect(get('[role=dialog]').textContent).toContain('launchctl kickstart')
  const invited = { name: 'lab', enrollment: 'invited', enrollment_expires: '2026-03-01T10:15:00Z' }
  update({ ...page, Hosts: [invited, { name: 'other', enrollment: 'pending approval' }] })
  await nextTick()
  expect(get('tbody time').getAttribute('datetime')).toBe(invited.enrollment_expires)
  expect(get('tbody').textContent).toContain('Agentenprotokoll')
  expect(get('[role=dialog] button[aria-haspopup=dialog]')).toBeNull()
  const pending = { ...invited, enrollment: 'pending approval', key_sha256: 'new-key' }
  update({ ...page, Hosts: [pending] })
  await nextTick()
  expect(get('tbody button[aria-label="Host freigeben"]')).toBeTruthy()
  get('[role=dialog] button[aria-haspopup=dialog]').click()
  await nextTick()
  expect(get('[role=dialog] code').textContent).toBe('new-key')
  expect((get('[role=dialog] input[name=fingerprint]') as HTMLInputElement).value).toBe('')
  expect(useUI().invitation).toBeUndefined()
  expect(fetch).toHaveBeenCalledTimes(2)
  update({ ...page, Hosts: [expired] })
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
  expect(get('tbody button[aria-haspopup=dialog]').textContent).toBe('Erneut einladen')
})

it('copies each invitation value separately and selects it when clipboard access fails', async () => {
  mockLiveUpdates()
  await open('/admin/hosts', { ...base, Title: 'Hosts', HasHosts: true })
  const ui = useUI()
  ui.preference('lang', 'de')
  ui.invitation = { host: 'worker-01', Invitation: 'test-code', Command: 'run-agent -data=/state' }
  await nextTick()
  const writeText = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  const copyCode = get('[role=dialog] button[aria-label="Registrierungscode kopieren"]')
  const copyCommand = get('[role=dialog] button[aria-label="Befehl kopieren"]')
  for (const button of [copyCode, copyCommand]) {
    expect(button.querySelector('svg.icon')).toBeTruthy()
    expect(button.textContent?.trim()).toBe('')
    expect(button.title).toBe(button.getAttribute('aria-label'))
  }
  copyCode.click()
  await vi.waitFor(() =>
    expect(get('#notification[role=status]')?.textContent).toBe('Registrierungscode kopiert.'),
  )
  copyCommand.click()
  await vi.waitFor(() => expect(get('#notification[role=status]')?.textContent).toBe('Befehl kopiert.'))
  expect(writeText.mock.calls).toEqual([['test-code'], ['run-agent -data=/state']])

  writeText.mockRejectedValueOnce(new Error('Denied'))
  copyCode.click()
  await vi.waitFor(() =>
    expect(get('#notification[role=alert]')?.textContent).toBe('Kopiere den markierten Text manuell.'),
  )
  expect(window.getSelection()?.toString()).toBe('test-code')
})

it('hides invitation controls when host enrollment is disabled', async () => {
  mockLiveUpdates()
  await open('/admin/hosts', { ...base, Title: 'Hosts', HasHosts: false, Managed: false })
  expect(get('main').textContent).toContain('The host listener is disabled.')
  expect(get('main button')).toBeNull()
})

it('asks for confirmation before revoking host access via the trash icon', async () => {
  mockLiveUpdates()
  const { fetch } = await open('/admin/hosts', {
    ...base,
    Title: 'Hosts',
    HasHosts: true,
    Hosts: [
      { name: 'alpha', enrollment: 'revoked', Draining: true },
      { name: 'beta', enrollment: 'invited' },
    ],
  })
  expect(root.querySelectorAll('button[value=revoke]')).toHaveLength(1)
  const revoke = get('tbody tr:last-child button[value=revoke]')
  expect(revoke.textContent?.trim()).toBe('')
  expect(revoke.querySelector('svg.icon path')).toBeTruthy()
  expect(revoke.title).toBe('Revoke host access')
  useUI().preference('lang', 'de')
  await nextTick()
  expect(revoke.title).toBe('Host-Zugriff entziehen')
  expect(revoke.getAttribute('aria-label')).toBe(revoke.title)
  expect(revoke.getAttribute('aria-haspopup')).toBe('dialog')
  revoke.focus()
  revoke.click()
  await nextTick()
  expect(get('[role=dialog] h2').textContent).toBe('Host-Zugriff entziehen (beta)')
  expect(get('[role=dialog] p').textContent).toBe('Zugriff für diesen Host entziehen?')
  get('[role=dialog] button[aria-label="Schließen"]').click()
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
  expect(document.activeElement).toBe(revoke)
  expect(fetch).toHaveBeenCalledTimes(1)
  fetch.mockResolvedValueOnce(json({ Notice: 'Settings saved' }))
  revoke.click()
  await nextTick()
  get('[role=dialog] .items button').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    action: 'revoke',
    target: 'beta',
  })
})

it('uses the top bar pause for both agent actions without changing individual host drains', async () => {
  mockLiveUpdates()
  const host = { enrollment: 'enrolled', Fresh: true, Draining: false }
  const { fetch } = await open('/admin/hosts', {
    ...base,
    Title: 'Hosts',
    Pilot: true,
    Paused: false,
    HasHosts: true,
    ControllerBuild: { version: '1.2.3' },
    Hosts: [
      { ...host, name: 'mac', CanUpgradeAgent: true, report: { resources: { os: 'darwin' } } },
      { ...host, name: 'linux', report: { resources: {}, inventory: { agent: {}, update: {} } } },
    ],
  })
  const toggle = get('header [role=switch]')
  const upgrade = get('button[value="upgrade agent"]') as HTMLButtonElement
  const update = get('button[value="update agent"]') as HTMLButtonElement
  expect(upgrade.disabled && update.disabled).toBe(true)
  fetch.mockResolvedValueOnce(json({ Paused: true }))
  toggle.click()
  await vi.waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('false'))
  expect(upgrade.disabled || update.disabled).toBe(false)
  expect(upgrade.title).toBe('Generate upgrade command')
  expect(update.title).toBe('Update agent')
  expect(root.querySelectorAll('button[value=drain]')).toHaveLength(2)
  expect(get('button[value=revoke]')).toBeNull()
  fetch.mockResolvedValueOnce(json({ Paused: false }))
  toggle.click()
  await vi.waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('true'))
  expect(upgrade.disabled && update.disabled).toBe(true)
})

it('generates a one-time upgrade command for a drained legacy agent', async () => {
  const { update } = mockLiveUpdates()
  const host = {
    name: 'lab',
    enrollment: 'enrolled',
    Fresh: true,
    CanUpgradeAgent: true,
    report: { resources: { os: 'darwin', arch: 'arm64' } },
  }
  const page = { ...base, Title: 'Hosts', HasHosts: true, Hosts: [host] }
  const { fetch } = await open('/admin/hosts', page)
  const selector = 'button[value="upgrade agent"]'
  expect(get(selector).hasAttribute('disabled')).toBe(true)
  useUI().preference('lang', 'de')
  update({ ...page, Hosts: [{ ...host, Draining: true }] })
  await nextTick()
  expect(get(selector).title).toBe('Upgrade-Befehl erzeugen')
  fetch.mockResolvedValueOnce(
    json({ InstallCommand: 'one-time-secret', HostName: 'lab', Release: 'v1.2.3' }),
  )
  get(selector).click()
  await vi.waitFor(() => expect(get('[role=dialog] code')?.textContent).toBe('one-time-secret'))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toEqual({
    action: 'upgrade agent',
    target: 'lab',
    csrf: 'token',
  })
  expect(get('[role=dialog]').textContent).toContain('Einmalbefehl (v1.2.3)')
  expect(get('[role=dialog]').textContent).not.toContain('Flutter')
  expect(get('[role=dialog] button[aria-label="Befehl kopieren"]')).toBeTruthy()
  update({ ...page, Hosts: [{ ...host, CanUpgradeAgent: false }] })
  await nextTick()
  expect(get(selector)).toBeNull()
  expect(get('[role=dialog] code').textContent).toBe('one-time-secret')
  get('[role=dialog] button.plain').click()
  await nextTick()
  expect(useUI().installer).toBeUndefined()
  expect(root.textContent).not.toContain('one-time-secret')
})

it('updates an individually drained, online, opted-in agent and shows live progress', async () => {
  const { update } = mockLiveUpdates()
  const host = {
    name: 'alpha',
    enrollment: 'enrolled',
    Fresh: true,
    Draining: true,
    report: { resources: { os: 'linux', arch: 'amd64' }, inventory: { agent: {}, update: {} } },
  }
  const page = {
    ...base,
    Title: 'Hosts',
    HasHosts: true,
    ControllerBuild: { version: '1.2.3' },
    Hosts: [
      host,
      { ...host, name: 'old', report: { resources: {} } },
      { ...host, name: 'off', Fresh: false },
    ],
  }
  const { fetch } = await open('/admin/hosts', page)
  const selector = 'button[value="update agent"]'
  expect(root.querySelectorAll(selector)).toHaveLength(1)
  get(selector).focus()
  get(selector).click()
  await nextTick()
  expect(get('[role=dialog][aria-modal=true] h2').textContent).toBe('Update agent (alpha)')
  expect(get('[role=dialog]').getAttribute('aria-describedby')).toBe(get('[role=dialog] p').id)
  expect(get('[role=dialog] p').textContent).toContain('controller release 1.2.3')
  expect(get('[role=dialog] .items button').textContent).toBe('Update agent')
  const cancel = get('[role=dialog] .secondary')
  expect(document.activeElement).toBe(cancel)
  cancel.click()
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
  expect(document.activeElement).toBe(get(selector))
  expect(fetch).toHaveBeenCalledTimes(1)
  get(selector).click()
  await nextTick()
  update({ ...page, Hosts: [{ ...host, Draining: false }] })
  await nextTick()
  get('[role=dialog] .items button').click()
  await nextTick()
  expect(fetch).toHaveBeenCalledTimes(1)
  expect(get('[role=alert]').textContent).toContain('This action is no longer available.')
  update(page)
  await nextTick()
  fetch.mockResolvedValueOnce(json({ Notice: 'Settings saved' }))
  get(selector).click()
  await nextTick()
  get('[role=dialog] .items button').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(get('[role=dialog]')).toBeNull()
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toEqual({
    action: 'update agent',
    target: 'alpha',
    csrf: 'token',
  })
  useUI().preference('lang', 'de')
  update({ ...page, Hosts: [{ ...host, AgentUpdate: 'Updating agent' }] })
  await nextTick()
  expect(get('tbody').textContent).toContain('Agent wird aktualisiert')
  expect(get(selector)).toBeNull()
  expect(get('button[value="accept jobs"]')).toBeNull()
  update({ ...page, Hosts: [{ ...host, Draining: false, AgentUpdate: 'Agent updated' }] })
  await nextTick()
  expect(get('tbody').textContent).toContain('Agent aktualisiert')
  expect(get(selector).hasAttribute('disabled')).toBe(true)
})

it.each([
  { draining: false, action: 'drain', label: 'Keine neuen Jobs annehmen' },
  { draining: true, action: 'accept jobs', label: 'Neue Jobs annehmen' },
])('submits $action from the icon button for the selected host', async ({ draining, action, label }) => {
  mockLiveUpdates()
  const { fetch } = await open('/admin/hosts', {
    ...base,
    Title: 'Hosts',
    HasHosts: true,
    Hosts: [{ name: 'alpha', enrollment: 'enrolled', Draining: draining }],
  })
  useUI().preference('lang', 'de')
  await nextTick()
  const button = get(`tbody button[value="${action}"]`)
  expect(button.title).toBe(label)
  expect(button.getAttribute('aria-label')).toBe(label)
  expect(button.textContent?.trim()).toBe('')
  expect(button.querySelector('svg.icon path')).toBeTruthy()
  fetch.mockResolvedValueOnce(json({ Notice: 'Settings saved' }))
  button.click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({ action, target: 'alpha' })
})

it('keeps the controller commit collapsed and links the listed GitHub organizations', async () => {
  const revision = 'a'.repeat(40)
  await open('/admin', {
    ...base,
    Title: 'Settings',
    Links: [],
    ControllerBuild: { version: 'v1', revision },
    Connections: [{ id: 1, organization: 'acme' }],
  })
  const details = get('section details') as HTMLDetailsElement
  expect(details.open).toBe(false)
  expect(details.querySelector('summary')?.textContent).toBe('v1')
  expect(get('section a[href="/admin/github"]').textContent).toBe('acme')
  expect(get('dl').textContent).toContain('Web interface')
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('dl').textContent).toContain('GitHub-Organisationen')
  expect(get('summary').title).toBe('Commit anzeigen')
  get('summary').click()
  expect(details.open).toBe(true)
  expect(details.textContent).toContain(revision)
})

it('shows file management without empty organization or commit controls', async () => {
  await open('/admin', {
    ...base,
    Title: 'Settings',
    Links: [],
    Managed: false,
    ControllerBuild: { version: 'v1' },
    Connections: null,
  })
  expect(get('dl').textContent).toContain('Configuration files')
  expect(get('dl code').textContent).toBe('v1')
  expect(get('dl details')).toBeNull()
  expect(get('dl a')).toBeNull()
})

it('saves separate host and runner timeouts in controller settings', async () => {
  const { fetch } = await open('/admin', {
    ...base,
    Title: 'Settings',
    Links: [],
    ControllerBuild: { version: 'test' },
    HostTimeoutSeconds: 30,
    RunnerTimeoutSeconds: 15,
  })
  useUI().preference('lang', 'de')
  await nextTick()
  const host = get('input[name=host_timeout_seconds]') as HTMLInputElement
  const runner = get('input[name=runner_timeout_seconds]') as HTMLInputElement
  expect(host.value).toBe('30')
  expect(runner.value).toBe('15')
  expect(get('button[value=timeouts]').textContent).toBe('Zeitlimits speichern')
  host.value = '4'
  expect(host.checkValidity()).toBe(false)
  host.value = '60'
  runner.value = '3601'
  expect(runner.checkValidity()).toBe(false)
  runner.value = '20'
  fetch.mockResolvedValueOnce(json({ Notice: 'Settings saved' }))
  get('button[value=timeouts]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toEqual({
    action: 'timeouts',
    csrf: 'token',
    host_timeout_seconds: '60',
    runner_timeout_seconds: '20',
  })
})

it('keeps elapsed report times moving without polling and clears timeout dates on reconnect', async () => {
  vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
  vi.setSystemTime(new Date('2026-03-01T10:00:59Z'))
  const { update } = mockLiveUpdates()
  const host = {
    name: 'alpha',
    enrollment: 'enrolled',
    Fresh: false,
    RunnerReportFresh: false,
    last_seen: '2026-03-01T10:00:00Z',
    OfflineSince: '2026-03-01T10:00:30Z',
    RunnerOfflineSince: '2026-03-01T10:00:15Z',
    report: { resources: {}, statuses: [{ id: 'rr-1', phase: 'running' }] },
  }
  const page = { ...base, Title: 'Hosts', HasHosts: true }
  const { fetch } = await open('/admin/hosts', {
    ...page,
    Hosts: [host, { name: 'beta', enrollment: 'invited' }],
  })
  expect(get('tbody tr:last-child').textContent).toContain('Never')
  expect(get('tbody tr:last-child time')).toBeNull()
  expect(get(`tbody time[datetime="${host.last_seen}"]`).textContent).toBe('59 sec. ago')
  expect(get(`tbody time[datetime="${host.OfflineSince}"]`)).toBeTruthy()
  get('button[aria-label="Details"]').click()
  useUI().preference('lang', 'de')
  vi.advanceTimersByTime(1000)
  await nextTick()
  expect(get(`tbody time[datetime="${host.last_seen}"]`).textContent).toBe('vor 1 Min.')
  expect(get(`[role=dialog] time[datetime="${host.RunnerOfflineSince}"]`)).toBeTruthy()
  expect(get('[role=dialog]').textContent).toContain('Letzte Meldung vor 1 Min.')
  expect(fetch).toHaveBeenCalledTimes(1)
  update({
    ...page,
    Hosts: [{ ...host, Fresh: true, RunnerReportFresh: true, last_seen: new Date().toISOString() }],
  })
  await nextTick()
  expect(get('tbody time').textContent).toBe('gerade eben')
  expect(get('[role=dialog]').textContent).not.toContain('Seit')
})

it('redirects old agent links to hosts and keeps agent details up to date', async () => {
  const { update } = mockLiveUpdates()
  const page = { ...base, Title: 'Hosts', Parents: null, HasHosts: true }
  const report = {
    resources: { parallel: 3, profiles: ['general', 'android'], profile_slots: { general: 2 } },
    inventory: { agent: { version: 'v1' } },
  }
  const last_seen = '2026-03-01T10:00:00Z'
  const host = { name: 'lab', enrollment: 'enrolled', Fresh: true, last_seen, report }
  const { fetch } = await open('/admin/agents', {
    ...page,
    Hosts: [host, { name: 'new', enrollment: 'enrolled' }],
  })
  expect(fetch.mock.calls[0][0]).toBe('/api/admin/hosts')
  expect(get('aside [aria-current=page]').getAttribute('href')).toBe('/admin/hosts')
  expect(get('aside a[href="/admin/agents"]')).toBeNull()
  expect(get('tbody [data-online=true]').textContent).toBe('Online')
  expect(get('tbody time').getAttribute('datetime')).toBe(last_seen)
  expect(get('tbody code').textContent).toBe('v1')
  expect(get('td[data-label="Runner slots"]').textContent).toBe('3')
  const profiles = get('td[data-label="Runner profiles"]').querySelectorAll('span')
  expect(Array.from(profiles, (profile) => profile.textContent)).toEqual(['general × 2', 'android × 1'])
  expect(get('tbody tr:last-child').textContent).toContain('Awaiting first report')
  get('button[aria-label="Details"]').click()
  await nextTick()
  expect(get('[role=dialog]').textContent).toContain('v1')
  useUI().preference('lang', 'de')
  update({ ...page, Hosts: [{ ...host, Fresh: false, report: { resources: report.resources } }] })
  await nextTick()
  expect(get('h1').textContent).toBe('Hosts')
  expect(get('tbody [data-online=false]').textContent).toBe('Offline')
  expect(get('tbody code').textContent).toBe('unbekannt')
  expect(get('[role=dialog]').textContent).not.toContain('v1')
  update({ ...page, Hosts: null })
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
  expect(get('tbody').textContent).toContain('Keine Hosts registriert.')
})

it('shows live runner jobs and a separate queue with eligible hosts', async () => {
  const { update } = mockLiveUpdates()
  const job = {
    Name: 'Build',
    URL: 'https://github.com/acme/app/actions/runs/1/job/2',
    Organization: 'acme',
    Repository: 'app',
  }
  const runner = {
    ID: 'rr-1',
    Host: 'lab',
    Profile: 'general',
    RunnerOnline: true,
    RunnerPhase: 'running',
    CurrentJob: job,
  }
  const page = {
    ...base,
    Title: 'Runners',
    Queued: 1,
    Jobs: [{ ...job, Name: 'Next', State: 'Queued', Waiting: { Hosts: ['lab'] } }],
  }
  await open('/runners', { ...page, Assignments: [runner] })
  expect(get('aside [aria-current=page]').getAttribute('href')).toBe('/runners')
  expect(get('table[aria-label=Runners] [data-online=true]')).toBeTruthy()
  expect(get('td[data-label="Current job"] a').getAttribute('href')).toBe(job.URL)
  expect(get('table[aria-label=Runners]').textContent).not.toContain('Next')
  expect(get('table[aria-label=Jobs] [data-state=Queued]').textContent).toBe('Queued')
  expect(get('main').textContent).toContain('Job queue (1)')
  expect(get('table[aria-label=Jobs] tbody').textContent).toContain('Next')
  expect(get('table[aria-label=Jobs] td[data-label=Host]').textContent).toContain('lab')
  useUI().preference('lang', 'de')
  update({ ...page, Assignments: [{ ...runner, RunnerOnline: false }] })
  await nextTick()
  expect(get('tbody [data-online=false]').textContent).toBe('Offline')
  expect(get('td[data-label="Aktueller Job"]').textContent).toContain('Zuletzt bekannter Job')
})

it('marks every runner offline when the host goes offline while the report stays open', async () => {
  const { update } = mockLiveUpdates()
  const host = {
    name: 'alpha',
    enrollment: 'enrolled',
    Fresh: true,
    RunnerReportFresh: true,
    Draining: true,
    report: {
      resources: {},
      statuses: [
        { id: 'rr-1', phase: 'running' },
        { id: 'rr-2', phase: 'running' },
      ],
    },
  }
  const page = { ...base, Title: 'Hosts', HasHosts: true }
  await open('/admin/hosts', { ...page, Hosts: [host, { name: 'beta', enrollment: 'invited' }] })
  expect(get('tbody [data-online=true]').textContent).toBe('Online')
  expect(get('tbody tr:last-child [data-online]')).toBeNull()
  get('button[aria-label="Details"]').click()
  await nextTick()
  expect(root.querySelectorAll('[role=dialog] [data-online=true]')).toHaveLength(2)
  useUI().preference('lang', 'de')
  update({ ...page, Hosts: [{ ...host, Fresh: false }] })
  await nextTick()
  expect(get('thead').textContent).toContain('Verbindung')
  expect(get('tbody [data-online=false]').textContent).toBe('Offline')
  expect(root.querySelectorAll('[role=dialog] [data-online=false]')).toHaveLength(2)
  expect(get('[role=dialog]').textContent).toContain('Zuletzt gemeldete Phase (läuft)')
  update({ ...page, Hosts: [{ ...host, RunnerReportFresh: false }] })
  await nextTick()
  expect(get('tbody [data-online=true]').textContent).toBe('Online')
  expect(root.querySelectorAll('[role=dialog] [data-online=false]')).toHaveLength(2)
  update({ ...page, Hosts: [host] })
  await nextTick()
  expect(root.querySelectorAll('[role=dialog] [data-online=true]')).toHaveLength(2)
})

it('updates runner connectivity independently of assignment phase', async () => {
  const { update } = mockLiveUpdates()
  const item = { ID: 'rr-1', Phase: 'registered', RunnerOnline: true }
  const page = { ...base, Title: 'Assignments', Pilot: true }
  await open('/assignments', { ...page, Assignments: [item, { ID: 'rr-2', Phase: 'closed' }] })
  expect(get('tbody [data-online=true]').textContent).toBe('Online')
  expect(get('tbody tr:last-child [data-online]')).toBeNull()
  const RunnerLastSeen = '2026-03-01T10:00:00Z'
  const RunnerOfflineSince = '2026-03-01T10:00:15Z'
  update({ ...page, Assignments: [{ ...item, RunnerOnline: false, RunnerLastSeen, RunnerOfflineSince }] })
  await nextTick()
  expect(get('tbody [data-online=false]').textContent).toBe('Offline')
  expect(get(`tbody time[datetime="${RunnerOfflineSince}"]`)).toBeTruthy()
  expect(get(`tbody time[datetime="${RunnerLastSeen}"]`).title).toBe('2026-03-01 10:00:00 UTC')
  expect(get('tbody a').getAttribute('href')).toBe('/admin/runner?id=rr-1')
})

function reportValue(label: string) {
  const term = Array.from(root.querySelectorAll('[role=dialog] dt')).find((dt) => dt.textContent === label)
  return term?.nextElementSibling?.textContent
}

it('shows reported slots in the host list and groups long identifiers in the live dialog', async () => {
  const { update } = mockLiveUpdates()
  const page = { ...base, Title: 'Hosts', HasHosts: true }
  const revision = 'a'.repeat(40)
  const image = 'ghcr.io/derdeno/runrs-runr-general@sha256:' + 'b'.repeat(64)
  const image_id = 'sha256:' + 'c'.repeat(64)
  const inventory = {
    agent: { version: 'v1', revision },
    runners: {
      general: { image, image_id, image_build: { version: 'v2', revision }, github_runner: '2.339.1' },
      android: { image: 'android:dev' },
    },
  }
  const host = { name: 'lab', enrollment: 'enrolled', report: { resources: { parallel: 2 }, inventory } }
  await open('/admin/hosts', { ...page, Hosts: [host, { name: 'new', enrollment: 'invited' }] })
  expect(get('thead').textContent).toContain('Runner slots')
  expect(get('td[data-label="Runner slots"]').textContent).toBe('2')
  expect(get('tr:last-child td[data-label="Runner slots"]').textContent).toBe('—')
  get('button[aria-label="Details"]').click()
  await nextTick()
  expect(get('[role=dialog] table').textContent).toContain('Local image unavailable')
  expect(get('[role=dialog] table').textContent).toContain('2.339.1')
  expect(get('[role=dialog] table').textContent).toContain('v2')
  expect(get('[role=dialog] table').textContent).not.toContain(image_id)
  const details = get('[role=dialog] details')
  expect(details.hasAttribute('open')).toBe(false)
  for (const value of [image, image_id, revision]) expect(details.textContent).toContain(value)
  get('[role=dialog] summary').click()
  useUI().preference('lang', 'de')
  update({ ...page, Hosts: [{ ...host, report: { ...host.report, resources: { parallel: 1 } } }] })
  await nextTick()
  expect(get('td[data-label="Runner-Slots"]').textContent).toBe('1')
  expect(reportValue('Runner-Slots')).toBe('1')
  expect(get('[role=dialog] details[open] summary').textContent).toBe('Technische Details')
})

it('shows native runner versions without an image column on macOS', async () => {
  mockLiveUpdates()
  const report = {
    resources: { os: 'darwin', arch: 'arm64', profiles: ['macos'], toolchains: { swift: '6.2' } },
    inventory: { agent: {}, runners: { macos: { github_runner: '2.339.1' } } },
  }
  await open('/admin/hosts', {
    ...base,
    Title: 'Hosts',
    HasHosts: true,
    Hosts: [{ name: 'mac', enrollment: 'enrolled', report }],
  })
  get('button[aria-label="Details"]').click()
  await nextTick()
  expect(get('[role=dialog] table').textContent).not.toContain('Image build')
  expect(get('[role=dialog] table').textContent).toContain('2.339.1')
  expect(get('[role=dialog]').textContent).toContain('swift')
  expect(get('[role=dialog] details')).toBeNull()
})

it('formats available RAM and free disk space in the host dialog across languages and updates', async () => {
  const { update } = mockLiveUpdates()
  const page = { ...base, Title: 'Hosts', HasHosts: true }
  const host = {
    name: 'alpha',
    enrollment: 'enrolled',
    Fresh: true,
    RunnerReportFresh: true,
    report: {
      resources: { free_ram_bytes: 8_543_210_000, disks: [{ path: '/work', free_bytes: 750_000_000 }] },
    },
  }
  await open('/admin/hosts', { ...page, Hosts: [host] })
  get('button[aria-label="Details"]').click()
  await nextTick()
  expect(reportValue('Available RAM')).toBe('8.5 GB')
  expect(get('[role=dialog]').textContent).toContain('750 MB free')
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('[role=dialog] [title="8.543.210.000 B"]').textContent).toBe('8,5 GB')
  expect(reportValue('Verfügbarer RAM')).toBe('8,5 GB')
  expect(get('[role=dialog]').textContent).toContain('750 MB frei')
  const resources = { free_ram_bytes: 512_000_000, disks: [{ path: '/work', free_bytes: 0 }] }
  update({ ...page, Hosts: [{ ...host, report: { resources } }] })
  await nextTick()
  expect(reportValue('Verfügbarer RAM')).toBe('512 MB')
  expect(get('[role=dialog]').textContent).toContain('0 B frei')
})

it('keeps the correct live host report and submits approval for the selected host', async () => {
  const { update } = mockLiveUpdates()
  const host = {
    name: 'alpha',
    enrollment: 'enrolled',
    last_seen: '2026-03-01T10:00:00Z',
    Fresh: true,
    RunnerReportFresh: true,
    report: { resources: { os: 'linux', arch: 'amd64', cpus: 2 } },
  }
  const pending = { name: 'beta', enrollment: 'pending approval', key_sha256: 'abc' }
  const page = { ...base, Title: 'Hosts', HasHosts: true, Hosts: [host, pending] }
  const { fetch } = await open('/admin/hosts', page)
  expect(get('tbody tr:first-child button[value=drain]')).toBeTruthy()
  expect(get('tbody tr:first-child button[value=revoke]')).toBeNull()
  const details = get('tbody button[aria-label="Details"]')
  expect(details.title).toBe('Details')
  expect(details.textContent?.trim()).toBe('')
  expect(details.querySelector('svg.icon circle')).toBeTruthy()
  details.click()
  await nextTick()
  expect(get('[role=dialog] h2').textContent).toBe('Details (alpha)')
  expect(reportValue('CPU cores')).toBe('2')
  update({ ...page, Hosts: [pending, { ...host, Draining: true, report: { resources: { cpus: 4 } } }] })
  await nextTick()
  expect(reportValue('CPU cores')).toBe('4')
  expect(get('tbody tr:last-child button[value=revoke]').dataset.confirm).toBeTruthy()
  get('[role=dialog] button.plain').click()
  await nextTick()
  const approve = get('tbody tr:first-child button[aria-label="Approve host"]')
  expect(approve.title).toBe('Approve host')
  expect(approve.textContent?.trim()).toBe('')
  expect(approve.querySelector('svg.icon path')).toBeTruthy()
  useUI().preference('lang', 'de')
  await nextTick()
  expect(approve.title).toBe('Host freigeben')
  expect(approve.getAttribute('aria-label')).toBe(approve.title)
  approve.click()
  await nextTick()
  expect(get('[role=dialog] button[value=approve]').textContent).toBe('Host freigeben')
  expect(get('[role=dialog] code').textContent).toBe('abc')
  const input = get('[role=dialog] [name=fingerprint]') as HTMLInputElement
  expect(input.value).toBe('')
  input.value = 'abc'
  input.dispatchEvent(new Event('input'))
  update(page)
  await nextTick()
  fetch.mockResolvedValueOnce(json({ Notice: 'Rejected' }, 400))
  get('button[value=approve]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toEqual({
    action: 'approve',
    target: 'beta',
    fingerprint: 'abc',
    csrf: 'token',
  })
})

it('shows the GitHub App name instead of its installation ID in the sync overview', async () => {
  mockLiveUpdates()
  await open('/', {
    ...base,
    Title: 'Overview',
    Sync: [{ Organization: 'acme', App: 'acme-ci', Installation: 12345, LastSuccess: 'Pending' }],
  })
  const table = get('table[aria-label="GitHub sync"]')
  expect(Array.from(table.querySelectorAll('td'), (cell) => cell.textContent)).toEqual([
    'acme',
    'acme-ci',
    'Pending',
  ])
  useUI().preference('lang', 'de')
  await nextTick()
  expect(table.getAttribute('aria-label')).toBe('GitHub-Abgleich')
  expect(Array.from(table.querySelectorAll('th'), (cell) => cell.textContent)).toEqual([
    'Organisation',
    'GitHub App',
    'Letzter erfolgreicher Abgleich',
  ])
  expect(table.textContent).toContain('Ausstehend')
})

it('explains agent messages in saved assignment history in both languages', async () => {
  await open('/admin/runner', {
    ...base,
    Title: 'Assignment history',
    Items: [
      { Phase: 'closed', Reason: 'native toolchain or installation account unavailable' },
      { Phase: 'closed', Reason: 'managed cache requires a GitHub installation' },
    ],
  })
  expect(get('tbody').textContent).toContain('organization’s CI account')
  expect(get('tbody').textContent).toContain('GitHub App installation ID')
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('tbody').textContent).toContain('CI-Konto der Organisation')
  expect(get('tbody').textContent).toContain('GitHub-App-Installations-ID')
})

it('labels only GitHub App installation targets in the audit log', async () => {
  const entry = { At: '2026-01-01T00:00:00Z', Actor: 'admin', Target: '12345', Detail: 'active' }
  await open('/admin/audit', {
    ...base,
    Title: 'Audit log',
    History: ['connection', 'test connection', 'repository', 'pilot', 'drain'].map((Action) => ({
      ...entry,
      Action,
    })),
  })
  const targets = () => Array.from(root.querySelectorAll('tbody td:nth-child(4)'), (td) => td.textContent)
  expect(targets()).toEqual([...Array(4).fill('GitHub App installation ID 12345'), '12345'])
  useUI().preference('lang', 'de')
  await nextTick()
  expect(targets()).toEqual([...Array(4).fill('GitHub-App-Installations-ID 12345'), '12345'])
})

it('shows a single localized result for finished jobs and the current phase otherwise', async () => {
  mockLiveUpdates()
  const Jobs = ['success', 'failure', 'skipped', 'cancelled', 'timed_out', ''].map((Conclusion, id) => ({
    URL: 'https://github.com/job/' + id,
    State: 'Completed',
    Host: Conclusion === 'skipped' ? '' : 'linux-1',
    Conclusion,
    Waiting: {},
  }))
  await open('/', { ...base, Title: 'Overview', Jobs })
  expect(get('.row h2').textContent).toBe('Jobs')
  expect(get('th:nth-child(5)').textContent).toBe('Host')
  expect(get('tbody td[data-label=Host]').textContent?.trim()).toBe('linux-1')
  expect(get('tbody tr:nth-child(3) td[data-label=Host]').textContent?.trim()).toBe('—')
  const statuses = () => Array.from(root.querySelectorAll('tbody td:nth-child(4)'), (td) => td.textContent)
  expect(statuses()).toEqual(['Succeeded', 'Failed', 'Skipped', 'Cancelled', 'Timed out', 'Completed'])
  expect(get('[data-conclusion=failure]').textContent).toBe('Failed')
  expect(root.querySelectorAll('[data-state=Completed]')).toHaveLength(1)
  useUI().preference('lang', 'de')
  await nextTick()
  expect(statuses()).toEqual([
    'Erfolgreich',
    'Fehlgeschlagen',
    'Übersprungen',
    'Abgebrochen',
    'Zeitüberschreitung',
    'Abgeschlossen',
  ])
})

it('displays job names as text, preserves filters on live updates and closes the stream on navigation', async () => {
  const { close, update } = mockLiveUpdates()
  const page = { ...base, Title: 'Jobs', Status: 'Queued', Jobs: null }
  const { router, fetch } = await open('/jobs?status=Queued', page)
  expect(get('aside [aria-current=page]').textContent?.trim()).toBe('Jobs')
  expect((get('select[name=status]') as HTMLSelectElement).value).toBe('Queued')
  expect(get('td[colspan]').getAttribute('colspan')).toBe('7')
  const input = get('input[name=organization]') as HTMLInputElement
  input.value = 'sample'
  input.dispatchEvent(new Event('input'))
  const job = {
    Name: 'Build <demo>',
    URL: 'https://github.com/',
    State: 'Queued',
    Waiting: {},
    Organization: 'sample',
    Repository: 'api-gateway',
  }
  update({ ...page, Jobs: [job] })
  await nextTick()
  expect(input.value).toBe('sample')
  expect(get('tbody a').textContent).toBe('Build <demo>')
  expect(get('tbody .job-repo').textContent).toBe('sample/api-gateway')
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
  expect(card.querySelector('a[target="_blank"]')?.getAttribute('title')).toBe(
    'Öffnet sich in einem neuen Tab',
  )
  expect(card.querySelector('h2')?.textContent).toBe('Logo für deine GitHub App')
  expect(card.querySelector('p')?.textContent).toContain('PNG-Datei hochlädst')
})

it('opens management in a dialog for the selected GitHub App and leaves its table in place', async () => {
  await open('/admin/configuration?section=github', {
    ...base,
    Title: 'GitHub Apps',
    Apps: [
      {
        Name: 'ci',
        Slug: 'ci',
        Installations: [
          { id: 5, organization: 'alpha', repositories: [{ id: 12 }] },
          { id: 9, organization: 'beta', repositories: null },
        ],
      },
      { Name: 'new', Slug: 'new', Installations: null },
    ],
    Groups: { 5: 'alpha-runners' },
  })
  expect(get('#github [role=dialog]')).toBeNull()
  get('button[aria-label="Manage app (ci)"]').click()
  await nextTick()
  expect(get('[role=dialog] h2').textContent).toBe('Manage app (ci)')
  expect(get('[role=dialog] a[href="/admin/configuration?app=ci"]')).toBeTruthy()
  expectExternalTarget('[role=dialog] a[href="https://github.com/apps/ci/installations/new"]')
  const table = get('#github table[aria-label="Organizations (ci)"]')
  expect(table.closest('[role=dialog]')).toBeNull()
  const cells = (selector: string) =>
    Array.from(table.querySelectorAll(selector), (cell) => cell.textContent)
  expect(cells('td')).toEqual(['alpha', 'alpha-runners', '1', 'beta', '—', '0'])
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('[role=dialog] h2').textContent).toBe('App verwalten (ci)')
  expect(cells('th')).toEqual(['Organisation', 'Runner-Gruppe', 'Ausgewählte Repositories'])
  get('[role=dialog] button[aria-label="Schließen"]').click()
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
  get('button[aria-label="App verwalten (new)"]').click()
  await nextTick()
  expect(get('[role=dialog] a[href="/admin/configuration?app=new"]')).toBeTruthy()
  document.dispatchEvent(new KeyboardEvent('keydown', { code: 'Escape' }))
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
})

it('copies the webhook URL of each GitHub App and skips apps without a URL', async () => {
  const apps = [
    { Name: 'alpha', HookURL: 'https://ci.example.org/webhooks/github/alpha' },
    { Name: 'beta', HookURL: 'https://ci.example.org/webhooks/github/beta' },
    { Name: 'offline', HookURL: '' },
  ]
  await open('/admin/configuration?section=github', { ...base, Title: 'GitHub Apps', Apps: apps })
  useUI().preference('lang', 'de')
  await nextTick()
  const writeText = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  for (const app of apps) {
    get(`button[aria-label="App verwalten (${app.Name})"]`).click()
    await nextTick()
    if (app.HookURL) {
      get('[role=dialog] button[aria-label="Webhook-URL kopieren"]').click()
      await vi.waitFor(() =>
        expect(get('#notification[role=status]')?.textContent).toBe('Webhook-URL kopiert.'),
      )
    } else {
      expect(get('[role=dialog] .copyable-code')).toBeNull()
    }
    get('[role=dialog] button[aria-label="Schließen"]').click()
    await nextTick()
  }
  expect(writeText.mock.calls).toEqual([[apps[0].HookURL], [apps[1].HookURL]])
})

it('asks for confirmation before removing a GitHub App via its trash icon', async () => {
  const { fetch } = await open('/admin/configuration?section=github', {
    ...base,
    Title: 'GitHub Apps',
    Apps: [{ Name: 'ci', Slug: 'ci' }],
  })
  get('button[aria-label="Manage app (ci)"]').click()
  await nextTick()
  const remove = get('[role=dialog] button[value="remove-app"]')
  expect(remove.textContent?.trim()).toBe('Remove from controller')
  expect(remove.querySelector('svg.icon path')).toBeTruthy()
  useUI().preference('lang', 'de')
  await nextTick()
  expect(remove.textContent?.trim()).toBe('Aus Controller entfernen')
  remove.focus()
  remove.click()
  await nextTick()
  const confirmation = get('[role=dialog][aria-describedby="confirmation-question"]')
  expect(confirmation.querySelector('h2')?.textContent).toBe('Aus Controller entfernen (ci)')
  expect(confirmation.querySelector('p')?.textContent).toBe(
    'Diese GitHub App aus dem Controller entfernen und die Verbindungen zu ihren Organisationen trennen?',
  )
  document.dispatchEvent(new KeyboardEvent('keydown', { code: 'Escape' }))
  await nextTick()
  expect(root.querySelectorAll('[role=dialog]')).toHaveLength(1)
  expect(document.activeElement).toBe(remove)
  expect(fetch).toHaveBeenCalledTimes(1)
  fetch.mockResolvedValueOnce(json({ Notice: 'GitHub App removed from the controller' }))
  remove.click()
  await nextTick()
  get('[role=dialog][aria-describedby="confirmation-question"] .items button').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({ action: 'remove-app', app: 'ci' })
})

it('opens separate GitHub App dialogs and discards credentials on cancel', async () => {
  await open('/admin/configuration?section=github', { ...base, Title: 'GitHub Apps' })
  const [importApp, createApp] = root.querySelectorAll<HTMLButtonElement>('#github .row button')
  expect(get('#github form')).toBeNull()
  importApp.click()
  await nextTick()
  const secret = get('[role=dialog] textarea[name=private_key]') as HTMLTextAreaElement
  secret.value = 'private'
  document.dispatchEvent(new KeyboardEvent('keydown', { code: 'Escape' }))
  await nextTick()
  expect(get('[role=dialog]')).toBeNull()
  createApp.click()
  await nextTick()
  expect(get('[role=dialog] button[value=manifest]')).toBeTruthy()
  expect(get('textarea[name=private_key]')).toBeNull()
})

it('copies the displayed test workflow with the selected organization’s runner group and YAML indentation', async () => {
  await open('/admin/configuration?section=verify', {
    ...base,
    Title: 'Test workflow',
    Profiles: { linux: {}, general: {}, 'linux-setup': {}, 'linux-docker': {} },
    Hosts: { lab: { Profiles: ['general'] } },
    Apps: [
      {
        Name: 'ci',
        Installations: [
          { id: 1, organization: 'alpha' },
          { id: 2, organization: 'beta' },
        ],
      },
    ],
    Groups: { 1: 'alpha-runners', 2: 'beta-runners' },
  })
  const writeText = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  const [alpha, beta] = root.querySelectorAll<HTMLDetailsElement>('#verify details')
  expect(alpha.querySelector('pre')?.textContent).toContain('group: "alpha-runners"')
  beta.open = true
  const yaml = beta.querySelector('pre')!.textContent
  expect(yaml).toContain('    runs-on:\n      group: "beta-runners"\n      labels: rr-general')
  expect(yaml).toContain('    steps:\n      - run: uname -sm')
  beta.querySelector<HTMLButtonElement>('button[aria-label="Copy workflow"]')!.click()
  await vi.waitFor(() => expect(get('[role=status]')?.textContent).toBe('Workflow copied.'))
  expect(writeText).toHaveBeenCalledWith(yaml)
  expect(beta.open).toBe(true)
})

it('edits runner budgets in MiB from the profile table', async () => {
  await open('/admin/configuration?section=profiles', {
    ...base,
    Title: 'Runner profiles',
    Profiles: { general: { cpus: 2, memory_bytes: 1073741824, min_free_bytes: 2097152, parallel: 3 } },
  })
  expect(get('tbody').textContent).toContain('1024')
  useUI().preference('lang', 'de')
  await nextTick()
  clickEditButton('Bearbeiten')
  await nextTick()
  expect(get('[role=dialog] [name=ram_mib]').getAttribute('min')).toBe('256')
  expect(Object.fromEntries(new FormData(get('[role=dialog] form') as HTMLFormElement))).toEqual({
    name: 'general',
    cpus: '2',
    ram_mib: '1024',
    disk_mib: '2',
    profile_parallel: '3',
  })
})

it('preserves inherited limits and the selected host profile', async () => {
  await open('/admin/limits', {
    ...base,
    Title: 'Resource limits',
    Pilot: true,
    Limits: [{ Scope: 'host-profile', Name: 'lab', Profile: 'linux', Limits: { reserve_cpu: 2 } }],
  })
  expect(get('tbody').textContent).toContain('Inherited')
  clickEditButton()
  await nextTick()
  get('[role=dialog] [name=remove]').click()
  const form = get('[role=dialog] form') as HTMLFormElement
  expect(form.getAttribute('action')).toBe('/admin')
  expect(Object.fromEntries(new FormData(form))).toMatchObject({
    target: 'lab',
    scope: 'host-profile',
    profile: 'linux',
    cpu: '2',
    parallel: '',
    remove: 'true',
  })
})

it('posts repository changes for the selected installation from the access dialog', async () => {
  const { fetch } = await open('/admin/github', {
    ...base,
    Title: 'GitHub access',
    Pilot: false,
    Connections: [
      {
        id: 8,
        organization: 'acme',
        App: 'ci',
        State: 'active',
        Repos: [{ id: 7, name: 'one', Selected: true }],
      },
    ],
  })
  expect(get('tbody small').textContent).toBe('GitHub App installation ID 8')
  clickEditButton()
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('tbody small').textContent).toBe('GitHub-App-Installations-ID 8')
  expect(root.textContent).toContain('eine eigene Installations-ID')
  expect(get('[role=dialog] button[value=pilot]')).toBeNull()
  fetch.mockResolvedValueOnce(json({ Notice: 'Rejected' }, 400))
  get('[role=dialog] button[value=repository]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    target: '8',
    repo: '7',
    value: 'false',
    action: 'repository',
    csrf: 'token',
  })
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
  password.dispatchEvent(new Event('input'))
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

it.each([
  ['en', 'Delete this archive?'],
  ['de', 'Dieses Archiv löschen?'],
])('confirms cache deletion in %s', async (lang, question) => {
  document.cookie = 'rr_lang=' + lang + '; Path=/'
  const { fetch } = await open('/admin/cache', {
    ...base,
    Title: 'Central cache',
    Revision: 2,
    Hosts: {},
    Available: true,
    Compatible: true,
    Status: { Limits: {}, Used: 0, Free: 0, External: 0 },
    Result: {},
    Objects: { Items: [{ ID: 'id', Path: 'archive.zip', Size: 256 }] },
  })
  get('button[value=delete]').click()
  await nextTick()
  expect(get('[role=dialog] p').textContent).toContain(question)
  expect(fetch).toHaveBeenCalledTimes(1)
  fetch.mockResolvedValueOnce(json({ Notice: 'Cache request accepted' }))
  get('[role=dialog] .items button').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(fetch.mock.calls[1][0]).toBe('/api/admin/cache')
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    csrf: 'token',
    id: 'id',
    action: 'delete',
    revision: '2',
  })
})

it('keeps cache changes and navigation within the selected source', async () => {
  const { fetch } = await open('/admin/cache?source=npm', {
    ...base,
    Title: 'Central cache',
    Revision: 3,
    Source: 'npm',
    Hosts: {},
    Available: true,
    Compatible: true,
    Status: { Sources: ['playwright', 'npm'], Limits: {}, Used: 0, Free: 0, External: 0 },
    Result: {},
    Objects: { Items: [] },
  })
  expect(get('section [aria-current=page]').textContent).toContain('npm')
  expect(get('section a').getAttribute('href')).toBe('/admin/cache?source=playwright')
  expect(get('input[name=origin]')).toBeNull()
  expect((get('input[name=source]') as HTMLInputElement).value).toBe('npm')
  fetch.mockResolvedValueOnce(json({ Notice: 'Cache request accepted' }))
  get('button[value=preview]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(fetch.mock.calls[1][0]).toBe('/api/admin/cache?source=npm')
})

it.each([
  ['en', 'All configured sources'],
  ['de', 'Alle konfigurierten Quellen'],
])('confirms the previewed global scope in %s even when the selection changes', async (lang, scopeName) => {
  document.cookie = 'rr_lang=' + lang + '; Path=/'
  const { fetch } = await open('/admin/cache?source=npm', {
    ...base,
    Title: 'Central cache',
    Revision: 7,
    Source: 'npm',
    Hosts: {},
    Available: true,
    Compatible: true,
    AllSources: true,
    IncludePins: true,
    Status: {
      ScopedPurge: true,
      Sources: ['playwright', 'npm'],
      Limits: {},
      Used: 0,
      Free: 0,
      External: 0,
    },
    Result: { Preview: 'checked', Count: 2, Bytes: 22 },
    Objects: { Items: [] },
  })
  const scope = get('button[value=preview]').closest('form')!.querySelector('select')!
  scope.value = 'package'
  scope.dispatchEvent(new Event('change'))
  await nextTick()
  expect(get('input[name=purgePackage]')).toBeTruthy()
  get('button[value=purge]').click()
  await nextTick()
  expect(get('[role=dialog] p').textContent).toContain(scopeName)
  expect(fetch).toHaveBeenCalledTimes(1)
  fetch.mockResolvedValueOnce(json({ Notice: 'Cache request accepted' }))
  get('[role=dialog] .items button').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  const body = Object.fromEntries(fetch.mock.calls[1][1].body)
  expect(body).toMatchObject({ action: 'purge', all: '', include: '', preview: 'checked', revision: '7' })
  expect(body).not.toHaveProperty('purgePackage')
})

const infraPage = {
  ...base,
  Title: 'Infrastructure',
  Revision: 4,
  Profiles: { linux: {} },
  Apps: [
    {
      Installations: [
        {
          id: 100,
          organization: 'test-org',
          runner_group_id: 10,
          repositories: [{ id: 3, name: 'private' }],
        },
      ],
    },
  ],
  Infrastructure: {
    Revision: 3,
    Versions: {},
    Pools: {},
    Providers: {
      lab: {
        Name: 'lab',
        Endpoint: 'https://pve.example.org',
        Scope: 'test',
        TokenID: 'runner@pve!lab',
        ACLTokenID: 'acl@pve!lab',
        Revision: 1,
        Node: 'n1',
        Bridge: 'vmbr1',
        DiskGiB: 32,
        TemplateID: 900,
        Approved: true,
        Checked: true,
      },
      other: {
        Name: 'other',
        Node: 'n2',
        Bridge: 'vmbr2',
        DiskGiB: 48,
        TemplateID: 901,
        Approved: true,
        Checked: true,
      },
      locked: { Name: 'locked', Locked: true, Approved: true },
    },
  },
}
it('edits providers in both languages without preloading a secret', async () => {
  await open('/admin/configuration?section=infrastructure', infraPage)
  expect(get('h1').textContent).toBe('Infrastructure')
  get('button[aria-label="Edit"]').click()
  await nextTick()
  const secret = get('input[name=token]') as HTMLInputElement
  expect(secret.type).toBe('password')
  expect(secret.value).toBe('')
  const acl = get('input[name=acl_token]') as HTMLInputElement
  expect(acl.type).toBe('password')
  expect(acl.value).toBe('')
  expect((get('input[name=acl_token_id]') as HTMLInputElement).value).toBe('acl@pve!lab')
  expect((get('input[name=scope]') as HTMLInputElement).readOnly).toBe(true)
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('h1').textContent).toBe('Infrastruktur')
  expect(get('[role=dialog]').textContent).toContain('Anbieter speichern')
  expect(get('[role=dialog]').textContent).toContain('Automatischer Gastdateizugriff')
})
it('updates the approved placement and disk limit on provider change', async () => {
  await open('/admin/configuration?section=infrastructure&tab=pools', infraPage)
  get('section button[aria-haspopup=dialog]').click()
  await nextTick()
  const select = get('select[name=provider]') as HTMLSelectElement
  expect(select.options.length).toBe(2)
  expect((get('input[name=disk]') as HTMLInputElement).max).toBe('32')
  select.value = 'other'
  select.dispatchEvent(new Event('change'))
  await nextTick()
  expect((get('input[name=disk]') as HTMLInputElement).max).toBe('48')
  expect(get('[role=dialog]').textContent).toContain('vmbr2')
  const label = get('input[name=label]') as HTMLInputElement
  label.value = 'rr-linux'
  label.dispatchEvent(new Event('input'))
  await nextTick()
  expect(get('[role=alert]').textContent).toContain('already in use')
})
it('confirms provider locks with the original revisions and handles an expired session', async () => {
  const { fetch, router } = await open('/admin/configuration?section=infrastructure', infraPage)
  get('button[value=infra-provider-lock]').click()
  await nextTick()
  expect(get('#confirmation-question').textContent).toContain('pause its pools')
  expect(fetch).toHaveBeenCalledTimes(1)
  fetch.mockResolvedValueOnce(json({}, 401))
  fetch.mockResolvedValueOnce(json({ Title: 'Sign in' }))
  get('[aria-describedby=confirmation-question] .items button').click()
  await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/login'))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    action: 'infra-provider-lock',
    name: 'lab',
    version: '1',
    infra_revision: '3',
    revision: '4',
    csrf: 'token',
  })
})

it('sends a bounded preview and shows a stale configuration error without activating', async () => {
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=pools', infraPage)
  get('section button[aria-haspopup=dialog]').click()
  await nextTick()
  const name = get('[role=dialog] input[name=name]') as HTMLInputElement
  name.value = 'small'
  fetch.mockResolvedValueOnce(
    json(
      {
        ...infraPage,
        Notice: 'The provider, pool or instance has changed. Reload this page.',
        NoticeError: true,
      },
      400,
    ),
  )
  get('[role=dialog] button[value=infra-preview]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    action: 'infra-preview',
    name: 'small',
    installation: '100',
    group: '10',
    provider: 'lab',
    version: '0',
    infra_revision: '3',
    min_ready: '0',
    max_instances: '1',
    max_creating: '1',
    csrf: 'token',
  })
  await vi.waitFor(() => expect(useUI().notice?.error).toBe(true))
  expect(get('[role=dialog]')).toBeTruthy()
  expect(get('button[value=infra-activate]')).toBeNull()
})

it('requires explicit confirmation before cloning', async () => {
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=pools', {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Versions: { small: 2 },
      Pools: {
        small: {
          Kind: 'proxmox',
          InstanceID: 'vm-abc',
          ProviderRevision: 1,
          VMID: 301,
          Enabled: true,
          Connection: { ID: 'lab' },
          Resources: { CPUs: 4, MemoryMiB: 4096, DiskGiB: 32 },
        },
      },
    },
  })
  get('button[value=infra-machine]').click()
  await nextTick()
  expect(get('#confirmation-question').textContent).toContain('real full clone')
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('shows only measured VM durations and the age of an open task', async () => {
  await open('/admin/configuration?section=infrastructure&tab=instances', {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Instances: [
        {
          ID: 'vm-timed',
          Pool: 'linux',
          State: 'running',
          Created: 1,
          CloneMS: 2500,
          StartMS: null,
          JITMS: 0,
          PendingMS: 800,
        },
      ],
    },
  })
  const row = get('#vm-timed').textContent
  expect(row).toContain('Clone duration 2.5 s')
  expect(row).toContain('Open task age 800 ms')
  expect(row).toContain('JIT registration 0 ms')
  expect(row).not.toContain('Start duration')
})

it('bounds automatic provisioning by the selected provider range', async () => {
  const providers = infraPage.Infrastructure.Providers
  await open('/admin/configuration?section=infrastructure&tab=pools', {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Providers: {
        ...providers,
        lab: { ...providers.lab, VMID: 301, LastVMID: 303 },
        east: { ...providers.lab, Name: 'east', Node: 'east', VMID: 401, LastVMID: 402, Approved: true },
        other: { ...providers.other, VMID: 501 },
      },
    },
  })
  get('section button[aria-haspopup=dialog]').click()
  await nextTick()
  get('input[name=automatic]').click()
  await nextTick()
  expect(get('input[name=max_instances]').getAttribute('max')).toBe('3')
  expect(get('input[name=idle_seconds]')).toBeTruthy()
  get('input[type=checkbox][value=east]').click()
  await nextTick()
  expect((get('input[name=extra_providers]') as HTMLInputElement).value).toBe('east')
  expect(get('input[name=max_instances]').getAttribute('max')).toBe('5')
  const provider = get('select[name=provider]') as HTMLSelectElement
  provider.value = 'other'
  provider.dispatchEvent(new Event('change'))
  await nextTick()
  expect(get('input[name=max_creating]').getAttribute('max')).toBe('1')
})
it('confirms a rolling template update separately from preview and keeps the routing label fixed', async () => {
  const lab = infraPage.Infrastructure.Providers.lab
  const pool = {
    Enabled: true,
    Automatic: true,
    Kind: 'proxmox',
    Label: 'rr-vm-small',
    Connection: { ID: 'lab' },
    Resources: { CPUs: 2, MemoryMiB: 4096, DiskGiB: 32 },
    MaxCreating: 1,
    MaxInstances: 1,
    MinReady: 1,
    Installation: 100,
    ProviderRevision: 1,
  }
  const page = {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Versions: { small: 2 },
      Pools: { small: pool },
      Providers: { lab, next: { ...lab, Name: 'next', Approved: false, TemplateID: 901 } },
    },
  }
  const url = '/admin/configuration?section=infrastructure&tab=pools'
  await open(url, page)
  get('li button[aria-haspopup=dialog]').click()
  await nextTick()
  expect((get('input[name=label]') as HTMLInputElement).readOnly).toBe(true)
  expect(get('select[name=provider]').textContent).toContain('next')
  const draft = { ...pool, Connection: { ID: 'next' }, TemplateRevision: 'new-digest' }
  const { fetch } = await open(url, {
    ...page,
    Infrastructure: { ...page.Infrastructure, Updates: { small: { Draft: draft } } },
  })
  expect(get('section').textContent).toContain('new-digest')
  useUI().preference('lang', 'de')
  await nextTick()
  get('button[value=infra-follow]').click()
  await nextTick()
  expect(get('#confirmation-question').textContent).toContain('Vorlagenrevision')
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('confirms automatic disposal before activating a real pool', async () => {
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=pools', {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Versions: { small: 2 },
      Pools: {
        small: {
          Automatic: true,
          VMIDEnd: 305,
          Kind: 'proxmox',
          InstanceID: 'seed',
          ProviderRevision: 1,
          VMID: 301,
          Enabled: false,
          Connection: { ID: 'lab' },
          Resources: { CPUs: 4, MemoryMiB: 4096, DiskGiB: 32 },
          MaxInstances: 3,
          MaxCreating: 2,
          MinReady: 1,
          IdleSeconds: 120,
        },
      },
    },
  })
  expect(get('section').textContent).toContain('12 vCPU')
  get('button[value=infra-activate]').click()
  await nextTick()
  expect(get('#confirmation-question').textContent).toContain('permanent disposal')
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('shows load and confirms node maintenance in German', async () => {
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=nodes', {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Nodes: [
        {
          Provider: 'lab',
          Fresh: true,
          At: 123000,
          Load: { CPUs: 8, CPUPercent: 12.5, TotalMiB: 16384, FreeMiB: 8192 },
          Booked: { CPUs: 2, MemoryMiB: 4096, DiskGiB: 32, Instances: 1 },
          PendingMiB: 4096,
          Busy: 1,
        },
      ],
      NodeLimits: { CPUPercent: 90, ReserveMiB: 1024, RequireFresh: true },
    },
  })
  expect(document.body.textContent).toContain('12.5%')
  useUI().preference('lang', 'de')
  await nextTick()
  get('button[value=infra-maintain]').click()
  await nextTick()
  expect(get('#confirmation-question').textContent).toContain('Laufende Jobs')
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('edits one budget for connections with the same cluster ID', async () => {
  const lab = infraPage.Infrastructure.Providers.lab
  const limit = { Instances: 3, Creating: 1, CPUs: 8, MemoryMiB: 4096, DiskGiB: 50, IPs: 3 }
  const page = {
    ...infraPage,
    Paused: true,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Providers: { lab, second: { ...lab, Name: 'second' } },
      Budgets: { test: limit },
      Usage: { test: { ...limit, CPUs: 4 } },
    },
  }
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=budgets', page)
  expect(get('section').textContent).toContain('4 / 8')
  expect(document.querySelectorAll('button[aria-label="Edit"]')).toHaveLength(1)
  get('button[aria-label="Edit"]').click()
  await nextTick()
  fetch.mockResolvedValueOnce(json(page))
  get('button[value=infra-budget]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    action: 'infra-budget',
    cpus: '8',
    memory: '4096',
    revision: '4',
    infra_revision: '3',
    version: '1',
  })
})
it('requires a confirmation before submitting a reviewed restore ticket', async () => {
  const page = {
    ...infraPage,
    Paused: true,
    Infrastructure: {
      ...infraPage.Infrastructure,
      RestoreLocked: true,
      Review: {
        Ready: true,
        Token: 'ticket',
        Entries: [{ Pool: 'lab', VMID: 310, Reason: 'Untracked VM' }],
      },
    },
  }
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=recovery', page)
  expect(get('section').textContent).toContain('Untracked VM')
  get('button[value=infra-release]').click()
  await nextTick()
  expect(fetch).toHaveBeenCalledTimes(1)
  expect(get('[role=dialog]').textContent).toContain('previous controller')
})

it('saves the Playwright policy independently for each VM pool during an outage', async () => {
  const { fetch } = await open('/admin/cache', {
    ...base,
    Title: 'Central cache',
    Revision: 8,
    Hosts: {},
    Pools: { fast: 'preferred', secure: 'off' },
    Origin: 'https://mirror.test',
    Available: false,
    Compatible: false,
    Status: {},
    Objects: {},
  })
  const mode = get('select[name="pool.secure"]') as HTMLSelectElement
  expect(mode.value).toBe('off')
  mode.value = 'required'
  fetch.mockResolvedValueOnce(json({ Notice: 'Cache request accepted' }))
  get('button[value=settings]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    revision: '8',
    action: 'settings',
    'pool.fast': 'preferred',
    'pool.secure': 'required',
    origin: 'https://mirror.test',
  })
})

it('shows the guest cache decision with the original pool and template revision', async () => {
  await open('/admin/configuration?section=infrastructure&tab=instances', {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Instances: [
        {
          ID: 'vm-1',
          Pool: 'lab',
          Node: 'node1',
          State: 'running',
          TemplateRevision: 'image-v1',
          PoolRevision: 4,
          CacheMode: 'preferred',
          CacheDecision: 'direct',
          CacheResult: 'Playwright cache unreachable',
          CacheCheckedAt: 10000,
        },
      ],
    },
  })
  expect(get('section').textContent).toContain('Direct Playwright downloads')
  expect(get('section').textContent).toContain('image-v1')
  expect(get('section').textContent).toContain('Pool revision 4')
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('section').textContent).toContain('Playwright-Cache nicht erreichbar')
})

it('shows the cleanup lock and reported Mac accounts on self-managed hosts', async () => {
  mockLiveUpdates()
  await open('/admin/hosts', {
    ...base,
    Title: 'Hosts',
    HasHosts: true,
    Hosts: [
      {
        name: 'mac',
        enrollment: 'enrolled',
        Fresh: true,
        RunnerReportFresh: true,
        CleanupBlocked: true,
        report: {
          resources: {
            os: 'darwin',
            arch: 'arm64',
            cpus: 4,
            parallel: 1,
            profiles: ['macos'],
            installations: [42001],
            disks: [],
          },
          statuses: [{ id: 'job-1', profile: 'macos', phase: 'exited', reason: 'cleanup not confirmed' }],
        },
      },
    ],
  })
  expect(get('tbody').textContent).toContain('Self-managed')
  expect(get('tbody').textContent).toContain('New jobs blocked')
  get('button[aria-label="Details"]').click()
  useUI().preference('lang', 'de')
  await nextTick()
  const details = get('[role=dialog]').textContent
  expect(details).toContain('bestätigten Bereinigung')
  expect(details).toContain('Schlüsselbundpfad')
  expect(details).toContain('42001')
})

it('keeps KVM disabled without an approved controller directory', async () => {
  await open('/admin/configuration?section=infrastructure', infraPage)
  get('section button[aria-haspopup=dialog]').click()
  await nextTick()
  expect((get('[role=dialog] option[value=libvirt]') as HTMLOptionElement).disabled).toBe(true)
  expect(get('[role=dialog]').textContent).toContain('RUNRS_LIBVIRT_ROOT')
})
it('offers local libvirt only with an operator-approved root and submits no Proxmox credentials', async () => {
  const page = { ...infraPage, Infrastructure: { ...infraPage.Infrastructure, LibvirtAvailable: true } }
  const { fetch } = await open('/admin/configuration?section=infrastructure', page)
  get('section button[aria-haspopup=dialog]').click()
  await nextTick()
  const driver = get('[role=dialog] select') as HTMLSelectElement
  driver.value = 'libvirt'
  driver.dispatchEvent(new Event('change'))
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('[role=dialog]').textContent).toContain('RAW-Vorlage')
  expect(get('input[name=token]')).toBeNull()
  for (const [key, value] of Object.entries({
    name: 'local',
    node: 'kvm01',
    bridge: 'rr-net',
    template: 'linux',
    sha256: 'a'.repeat(64),
    agent_version: 'devel',
    runner_version: '2.339.1',
  })) {
    const field = get('[role=dialog] input[name=' + key + ']') as HTMLInputElement
    field.value = value
  }
  fetch.mockResolvedValueOnce(json(page))
  get('[role=dialog] button[value=infra-provider-libvirt]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  const body = Object.fromEntries(fetch.mock.calls[1][1].body)
  expect(body).toMatchObject({
    name: 'local',
    action: 'infra-provider-libvirt',
    template: 'linux',
    sha256: 'a'.repeat(64),
  })
  expect(body.token).toBeUndefined()
})
it('selects only approved SSH targets without local KVM', async () => {
  const page = {
    ...infraPage,
    Infrastructure: { ...infraPage.Infrastructure, LibvirtRemotes: { lab: 'kvm01', second: 'kvm02' } },
  }
  await open('/admin/configuration?section=infrastructure', page)
  get('section button[aria-haspopup=dialog]').click()
  await nextTick()
  const driver = get('[role=dialog] select') as HTMLSelectElement
  driver.value = 'libvirt'
  driver.dispatchEvent(new Event('change'))
  await nextTick()
  const select = get('select[name=remote]') as HTMLSelectElement
  expect(Array.from(select.options, (o) => o.value)).toEqual(['lab', 'second'])
  select.value = 'second'
  select.dispatchEvent(new Event('change'))
  await nextTick()
  const node = get('input[name=node]') as HTMLInputElement
  expect(node.readOnly).toBe(true)
  expect(node.value).toBe('kvm02')
  expect(new FormData(node.form!).get('remote')).toBe('second')
  expect(get('input[name=endpoint]')).toBeNull()
})
it('previews UUID-based KVM pools with automatic limits and no VMID fields', async () => {
  const page = {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      LibvirtAvailable: true,
      Providers: {
        local: { ...infraPage.Infrastructure.Providers.lab, Name: 'local', Kind: 'libvirt', TemplateID: 0 },
      },
    },
  }
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=pools', page)
  get('section button[aria-haspopup=dialog]').click()
  await nextTick()
  expect(get('[role=dialog]').textContent).toContain('UUID')
  expect(get('[role=dialog]').textContent).not.toContain('VMID')
  const field = get('[role=dialog] input[name=name]') as HTMLInputElement
  field.value = 'linux'
  const age = get('input[name=ready_seconds]') as HTMLInputElement
  expect(age.value).toBe('')
  age.value = '120'
  const life = get('input[name=lifetime_seconds]') as HTMLInputElement
  life.value = '600'
  expect(get('[role=dialog]').textContent).toContain('VM lifecycle and time limits')
  fetch.mockResolvedValueOnce(json(page))
  get('[role=dialog] button[value=infra-preview]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    provider: 'local',
    ready_seconds: '120',
    lifetime_seconds: '600',
    job_seconds: '',
    automatic: 'yes',
    max_instances: '1',
    max_creating: '1',
  })
})

it('saves manifest requirements as a new provider revision without credentials', async () => {
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=templates', infraPage)
  get('section li button[aria-haspopup=dialog]').click()
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('[role=dialog]').textContent).toContain('Manifest bearbeiten')
  expect(get('[role=dialog]').textContent).toContain('Dateisystem und Netzwerk')
  expect(get('input[name=guest_cidr]')).toBeNull()
  get('input[name=network_check]').click()
  await nextTick()
  get('input[name=dhcp]').click()
  get('input[name=root_fs]').click()
  get('input[name=github_tls]').click()
  const subnet = get('input[name=guest_cidr]') as HTMLInputElement
  subnet.value = '10.1.0.0/16'
  const cores = get('[role=dialog] input[name=min_cpu]') as HTMLInputElement
  cores.value = '4'
  get('[role=dialog] input[name=nodejs]').click()
  fetch.mockResolvedValueOnce(json(infraPage))
  get('[role=dialog] button[value=infra-provider-manifest]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  const body = Object.fromEntries(fetch.mock.calls[1][1].body)
  expect(body).toMatchObject({
    name: 'lab',
    version: '1',
    infra_revision: '3',
    min_cpu: '4',
    git: 'yes',
    nodejs: 'yes',
    root_fs: 'yes',
    network_check: 'yes',
    dhcp: 'yes',
    github_tls: 'yes',
    guest_cidr: '10.1.0.0/16',
    action: 'infra-provider-manifest',
  })
  expect(body.token).toBeUndefined()
})
const trialPage = {
  ...infraPage,
  Infrastructure: {
    ...infraPage.Infrastructure,
    Providers: {
      lab: {
        ...infraPage.Infrastructure.Providers.lab,
        Approved: false,
        Manifest: { CPUs: 4, MemoryMiB: 8192, DiskGiB: 24, FreeMiB: 1024, Git: true },
        Trial: { State: 'running', Result: 'Passed', Instance: 'vm-one', Pool: 'sample' },
      },
    },
  },
}
it('requires confirmed deletion before approving the manifest', async () => {
  await open('/admin/configuration?section=infrastructure&tab=templates', trialPage)
  expect(get('section').textContent).toContain('Passed')
  expect(get('button[value=infra-provider-approve]')).toBeNull()
  expect(get('a[href$="#vm-one"]')).toBeTruthy()
})
it('previews exactly one test guest before manifest approval', async () => {
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=pools', trialPage)
  get('section button[aria-haspopup=dialog]').click()
  await nextTick()
  expect(get('[role=dialog]').textContent).toContain('Template test without JIT')
  const name = get('[role=dialog] input[name=name]') as HTMLInputElement
  name.value = 'sample'
  fetch.mockResolvedValueOnce(json(trialPage))
  get('[role=dialog] button[value=infra-preview]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    template_test: 'yes',
    cores: '4',
    memory: '8192',
    max_instances: '1',
    min_ready: '0',
    automatic: 'yes',
  })
})

it('shows the elevated class and requires explicit repository consent on every preview', async () => {
  const lab = {
    ...trialPage.Infrastructure.Providers.lab,
    Approved: true,
    Manifest: { ...trialPage.Infrastructure.Providers.lab.Manifest, Trust: 'docker-sudo', Timezone: 'UTC' },
  }
  const page = {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Providers: { lab, other: infraPage.Infrastructure.Providers.other },
    },
  }
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=pools', page)
  get('section button[aria-haspopup=dialog]').click()
  await nextTick()
  const checkbox = () => get('input[name=guest_rights]') as HTMLInputElement
  expect(checkbox().required).toBe(true)
  expect(checkbox().checked).toBe(false)
  expect(get('[role=dialog]').textContent).toContain('Docker + sudo')
  expect((get('input[name=label]') as HTMLInputElement).value).toBe('rr-vm-docker-sudo-linux')
  checkbox().click()
  const driver = get('select[name=provider]') as HTMLSelectElement
  driver.value = 'other'
  driver.dispatchEvent(new Event('change'))
  await nextTick()
  expect(checkbox()).toBeNull()
  driver.value = 'lab'
  driver.dispatchEvent(new Event('change'))
  await nextTick()
  expect(checkbox().checked).toBe(false)
  checkbox().click()
  ;(get('[role=dialog] input[name=name]') as HTMLInputElement).value = 'sample'
  fetch.mockResolvedValueOnce(json(page))
  get('[role=dialog] button[value=infra-preview]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    guest_rights: 'docker-sudo',
    automatic: 'yes',
    label: 'rr-vm-docker-sudo-linux',
  })
})
it('defaults the manifest to unprivileged and explains the local opt-in', async () => {
  await open('/admin/configuration?section=infrastructure&tab=templates', infraPage)
  get('section li button[aria-haspopup=dialog]').click()
  await nextTick()
  const trust = get('select[name=trust]') as HTMLSelectElement
  expect(trust.value).toBe('')
  expect(Array.from(trust.options, (x) => x.value)).toEqual(['', 'docker', 'sudo', 'docker-sudo'])
  trust.value = 'docker'
  trust.dispatchEvent(new Event('change'))
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('[role=dialog]').textContent).toContain('Vertrauensklasse')
  expect(get('[role=dialog]').textContent).toContain('-guest-trust docker')
})

it('selects compatible storage without submitting ACL secrets or saving the provider', async () => {
  const { fetch } = await open('/admin/configuration?section=infrastructure', infraPage)
  get('button[aria-label="Edit"]').click()
  await nextTick()
  const field = (s: string) => get('input[name=' + s + ']') as HTMLInputElement
  field('acl_token').value = 'private'
  const placement = {
    Node: 'n1',
    TemplateID: 900,
    Bridge: 'vmbr1',
    VLAN: 31,
    DiskGiB: 12,
    FreeGiB: 55,
    Storage: 'ssd',
    Template: 'linux',
  }
  fetch.mockResolvedValueOnce(
    json({
      NextVMID: 301,
      Pools: ['ci'],
      Version: '9.1',
      Targets: [
        { ...placement, Storage: 'small', FreeGiB: 23 },
        { ...placement, Storage: 'other', FreeGiB: 100, TemplateID: 901 },
        placement,
      ],
    }),
  )
  get('[data-inventory]').click()
  await vi.waitFor(() => expect(get('[data-auto-placement]')).toBeTruthy())
  const body = Object.fromEntries(fetch.mock.calls[1][1].body)
  expect(body).toMatchObject({
    action: 'infra-inventory',
    kind: 'proxmox',
    name: 'lab',
    version: '1',
    revision: '4',
    infra_revision: '3',
  })
  expect(body).not.toHaveProperty('acl_token')
  get('[data-auto-placement]').click()
  await nextTick()
  expect(field('storage').value).toBe('ssd')
  expect(field('vlan').value).toBe('31')
  expect(field('vmid').value).toBe('301')
  expect(field('resource_pool').value).toBe('ci')
  expect(fetch).toHaveBeenCalledTimes(2)
  field('endpoint').dispatchEvent(new Event('input', { bubbles: true }))
  await nextTick()
  expect(get('[data-auto-placement]')).toBeNull()
})
it('keeps KVM checksums independent of inventory and clears stale choices on host change', async () => {
  const { fetch } = await open('/admin/configuration?section=infrastructure', {
    ...infraPage,
    Infrastructure: { ...infraPage.Infrastructure, LibvirtRemotes: { lab: 'kvm01', second: 'kvm02' } },
  })
  get('section button[aria-haspopup=dialog]').click()
  await nextTick()
  const driver = get('[role=dialog] select') as HTMLSelectElement
  driver.value = 'libvirt'
  driver.dispatchEvent(new Event('change'))
  await nextTick()
  fetch.mockResolvedValueOnce(
    json({ Targets: [{ Node: 'kvm01', Template: 'linux', Bridge: 'ci', FreeGiB: 60, DiskGiB: 20 }] }),
  )
  get('[data-inventory]').click()
  await vi.waitFor(() => expect(get('[data-auto-placement]')).toBeTruthy())
  get('[data-auto-placement]').click()
  await nextTick()
  expect((get('input[name=template]') as HTMLInputElement).value).toBe('linux')
  expect((get('input[name=sha256]') as HTMLInputElement).value).toBe('')
  const select = get('select[name=remote]') as HTMLSelectElement
  select.value = 'second'
  select.dispatchEvent(new Event('change'))
  await nextTick()
  expect(get('[data-auto-placement]')).toBeNull()
})

function monitoringPage() {
  const group = {
    Active: 2,
    Pending: 1,
    OldestMS: 3500,
    CPUs: 4,
    DiskGiB: 50,
    MemoryMiB: 4096,
    CapacityUnknown: false,
    OldestInstance: 'vm-two',
    Unresolved: 0,
    JobErrors: 1,
    OperationErrors: 0,
    ProbeErrors: 0,
    Warnings: ['Boot'],
    Recent: [
      {
        Instance: 'vm-one',
        Kind: 'Job',
        Assignment: 'assignment-a',
        At: 200000,
        Job: 44,
        Pool: 'small',
        Provider: 'lab',
      },
    ],
    Durations: { Boot: { Average: 2500, P95: 4200, Max: 5400, Count: 12, Warning: true } },
  }
  return {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Thresholds: {
        Wait: 300,
        Clone: 600,
        Boot: 4,
        JIT: 30,
        Job: 3600,
        Cleanup: 300,
        Pending: 600,
        Errors: 3,
      },
      Monitoring: {
        At: 400000,
        Hours: 24,
        Total: group,
        Pools: { small: group },
        Providers: { lab: { ...group, Active: 1, Warnings: null, Recent: null, Durations: {} } },
      },
    },
  }
}
it('filters VM metrics and saves only versioned warning settings', async () => {
  const page = monitoringPage()
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=monitoring', page)
  expect(get('section table').textContent).toContain('High 4.2 s')
  expect(get('section').textContent).toContain('4 vCPU')
  expect(get('section').textContent).toContain('assignment-a')
  const scope = get('select[name=monitor_scope]') as HTMLSelectElement
  scope.value = 'provider/lab'
  scope.dispatchEvent(new Event('change'))
  await nextTick()
  expect(get('section').textContent).not.toContain('assignment-a')
  expect(get('section table').textContent).not.toContain('4.2 s')
  get('section button').click()
  await nextTick()
  const wait = get('input[name=wait]') as HTMLInputElement
  wait.value = '0'
  fetch.mockResolvedValueOnce(json(page))
  get('button[value=infra-monitor]').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    action: 'infra-monitor',
    name: 'monitoring',
    wait: '0',
    boot: '4',
    errors: '3',
    revision: '4',
    version: '0',
    infra_revision: '3',
  })
})
it('refreshes monitoring on demand and retains the last valid view on errors', async () => {
  const page = monitoringPage()
  const { fetch } = await open('/admin/configuration?section=infrastructure&tab=monitoring', page)
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('section').textContent).toContain('Warnschwellen')
  vi.useFakeTimers()
  get('input[name=monitor_refresh]').click()
  await nextTick()
  fetch.mockRejectedValueOnce(new Error())
  await vi.advanceTimersByTimeAsync(60000)
  expect(get('section').textContent).toContain('Aktualisierung fehlgeschlagen')
  expect(get('section').textContent).toContain('assignment-a')
  page.Infrastructure.Monitoring.Total.Recent[0].Assignment = 'assignment-b'
  fetch.mockResolvedValueOnce(json(page))
  await vi.advanceTimersByTimeAsync(60000)
  expect(get('section').textContent).toContain('assignment-b')
  expect(get('section').textContent).not.toContain('Aktualisierung fehlgeschlagen')
})

it('shows filtered diagnostics and confirms a shorter retention period', async () => {
  const page = {
    ...infraPage,
    Infrastructure: {
      ...infraPage.Infrastructure,
      Diagnostics: {
        Days: 14,
        Revision: 7,
        Page: 1,
        More: true,
        Entries: [
          {
            Instance: 'vm-a',
            Pool: 'pool-a',
            PoolRevision: 2,
            Generation: 1,
            Assignment: 'rr-a',
            Job: 123,
            Provider: 'lab',
            Exit: 0,
            Changed: 4000,
            Started: 1000,
            Running: 1500,
            Ended: 4000,
            Checked: true,
            Found: true,
            Partial: true,
            JobFailed: true,
            Categories: ['disk', 'tls'],
          },
        ],
      },
    },
  }
  const { fetch } = await open(
    '/admin/configuration?section=infrastructure&tab=diagnostics&match=rr-a',
    page,
  )
  expect(get('section').textContent).toContain('GitHub job failed')
  expect(get('section').textContent).toContain('Storage error')
  expect(get('section').textContent).toContain('Exit code 0')
  expect(get('section a[href*="page=2"]').getAttribute('href')).toContain('match=rr-a')
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('section').textContent).toContain('Gastuhr')
  get('section button').click()
  await nextTick()
  const days = get('input[name=days]') as HTMLInputElement
  days.value = '7'
  days.dispatchEvent(new Event('input'))
  await nextTick()
  get('button[value=infra-retention]').click()
  await nextTick()
  expect(fetch).toHaveBeenCalledTimes(1)
  expect(get('#confirmation-question').textContent).toContain('dauerhaft löschen')
  fetch.mockResolvedValueOnce(json(page))
  get('[aria-describedby=confirmation-question] .items button').click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    action: 'infra-retention',
    name: 'diagnostics',
    days: '7',
    revision: '4',
    policy_revision: '7',
    infra_revision: '3',
    csrf: 'token',
  })
})
