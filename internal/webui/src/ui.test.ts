// @vitest-environment jsdom
import { createApp, nextTick, type App as VueApp } from 'vue'
import { createPinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import PrimeVue from 'primevue/config'
import { afterEach, expect, it, vi } from 'vitest'
import App from './App.vue'
import { routes } from './routes'
import { useUI } from './store'

// jsdom exposes HTMLDialogElement but doesn't implement modal dialogs.
Object.assign(HTMLDialogElement.prototype, {
  showModal(this: HTMLDialogElement) {
    this.open = true
  },
  close(this: HTMLDialogElement) {
    this.open = false
  },
})

let app: VueApp
let root: HTMLElement
const link = { Title: 'Network', URL: '/admin/configuration', Icon: 'globe' }
const settings = { Title: 'Settings', URL: '/admin' }
const base = { CSRF: 'token', Managed: true, Links: [link], Parents: [settings] }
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
  expect(get('#hosts tbody').textContent).toContain('No hosts configured.')
  expect(get('dialog')).toBeNull()
  get('#hosts button[aria-haspopup=dialog]').click()
  await nextTick()
  const form = get('#edit form') as HTMLFormElement
  expect(new FormData(form).getAll('profiles')).toEqual(['general'])
  const platform = get('[name=platform]') as HTMLSelectElement
  platform.value = 'darwin-arm64'
  platform.dispatchEvent(new Event('change'))
  await nextTick()
  expect(new FormData(form).getAll('profiles')).toEqual(['macos'])
  expect(new FormData(form).has('host_parallel')).toBe(false)
  expect(get('[name=docker]').hasAttribute('disabled')).toBe(true)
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

it('edits the selected host, resets on cancel and keeps failed submissions in the dialog', async () => {
  const { fetch } = await open('/admin/configuration?section=hosts', {
    ...base,
    Title: 'Host setup',
    Hosts: { lab: { Platform: 'linux-arm64', Profiles: ['linux'] } },
    Revision: 8,
  })
  expect(get('#hosts tbody tr').textContent).toContain('lab')
  clickEditButton('Edit host')
  await nextTick()
  expect(get('dialog[open] [name=name]').hasAttribute('readonly')).toBe(true)
  expect(Object.fromEntries(new FormData(get('dialog form') as HTMLFormElement))).toMatchObject({
    name: 'lab',
    platform: 'linux-arm64',
    profiles: 'linux',
  })
  get('dialog button.secondary').click()
  await nextTick()
  expect(get('dialog')).toBeNull()
  get('#hosts .row button').click()
  await nextTick()
  const name = get('dialog [name=name]') as HTMLInputElement
  expect(name.value).toBe('')
  name.value = 'lab'
  name.dispatchEvent(new Event('input'))
  expect(name.validity.customError).toBe(true)
  name.value = 'new-host'
  name.dispatchEvent(new Event('input'))
  fetch.mockResolvedValueOnce(json({ Notice: 'Rejected' }, 400))
  get('button[value=host]').click()
  await vi.waitFor(() => expect(get('dialog [role=alert]')?.textContent).toBe('Rejected'))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    name: 'new-host',
    platform: 'linux-amd64',
    profiles: 'general',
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
  expect(get('dialog')).toBeNull()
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
  await vi.waitFor(() => expect(get('dialog[open] code')?.textContent).toBe(command))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    name: 'mac',
    action: 'installer',
    csrf: 'token',
    revision: '7',
  })
  expect(get('table').textContent).not.toContain(command)
  expect(get('dialog h2').textContent).toBe('Installationsbefehl (mac)')
  expect(get('dialog a').getAttribute('href')).toBe('/admin/hosts')
  expect(get('dialog').textContent).toContain('Einmalbefehl (v1.2.3)')
  expect(get('dialog').textContent).toContain('Xcode')
  expect(get('dialog').textContent).toContain('root oder einem Administrator')
  const writeText = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  get('dialog button[aria-label="Befehl kopieren"]').click()
  await vi.waitFor(() => expect(get('dialog [role=status]')?.textContent).toBe('Befehl kopiert.'))
  expect(writeText).toHaveBeenCalledWith(command)
  get('dialog button.plain').click()
  await nextTick()
  expect(get('dialog')).toBeNull()
  expect(useUI().installer).toBeUndefined()

  fetch.mockResolvedValueOnce(
    json({ InstallCommand: 'linux-command', HostName: 'linux', Release: 'v1.2.3' }),
  )
  linux.click()
  await vi.waitFor(() => expect(get('dialog[open] code')?.textContent).toBe('linux-command'))
  expect(get('dialog').textContent).not.toContain('Xcode')
  fetch.mockResolvedValueOnce(json({ ...base, Title: 'Network' }))
  await router.push('/admin/configuration')
  await vi.waitFor(() => expect(useUI().installer).toBeUndefined())
})

it('explains how to apply saved profiles without another host approval', async () => {
  const { fetch } = await open('/admin/configuration?section=hosts', {
    ...base,
    Title: 'Host setup',
    Hosts: { lab: { Platform: 'linux-amd64', Profiles: ['general', 'android'] } },
  })
  useUI().preference('lang', 'de')
  fetch.mockResolvedValueOnce(
    json({ InstallCommand: 'update-lab', HostName: 'lab', Release: '', ProfileUpdate: true }),
  )
  get('button[value=installer]').click()
  await vi.waitFor(() => expect(get('dialog[open] code')?.textContent).toBe('update-lab'))
  expect(get('dialog h2').textContent).toBe('Runner-Profile aktualisieren (lab)')
  expect(get('dialog').textContent).toContain('startet den Agenten neu')
  expect(get('dialog').textContent).not.toContain('Einmalbefehl ()')
  expect(get('dialog a').textContent).toBe('Profile unter „Hosts“ prüfen')
})

function mockLiveUpdates() {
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
  return { close, update: (page: object) => source.onmessage({ data: JSON.stringify(page) }) }
}

it('creates an invitation in a dialog and keeps the code available across live updates until closed', async () => {
  const { update } = mockLiveUpdates()
  const page = { ...base, Title: 'Hosts', HasHosts: true, Hosts: null }
  const { fetch } = await open('/admin/hosts', page)
  expect(get('tbody').textContent).toContain('No hosts registered.')
  expect(get('dialog')).toBeNull()
  get('.row button').click()
  await nextTick()
  const input = get('dialog[open] [name=target]') as HTMLInputElement
  input.value = 'worker-01'
  update(page)
  await nextTick()
  expect(get('dialog [name=target]')).toBe(input)
  fetch.mockResolvedValueOnce(json({ Notice: 'Rejected' }, 400))
  get('button[value=invite]').click()
  await vi.waitFor(() => expect(get('dialog [role=alert]')?.textContent).toBe('Rejected'))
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
  await vi.waitFor(() => expect(get('dialog code')?.textContent).toBe('test-code'))
  update({ ...page, Hosts: [{ name: 'worker-01', enrollment: 'invited' }] })
  await nextTick()
  expect(get('tbody').textContent).toContain('worker-01')
  expect(get('dialog h2').textContent).toContain('worker-01')
  expect(get('dialog code').textContent).toBe('test-code')
  expect(get('dialog').textContent).toContain('run-agent')
  expect(get('button[value=invite]')).toBeNull()
  get('dialog').dispatchEvent(new Event('cancel', { cancelable: true }))
  await nextTick()
  expect(get('dialog')).toBeNull()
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
  const target = get('dialog [name=target]') as HTMLInputElement
  expect(target.value).toBe('lab')
  expect(target.readOnly).toBe(true)
  fetch.mockResolvedValueOnce(json({ Invitation: 'new-code', Command: 'run-agent' }))
  get('dialog button[value=invite]').click()
  await vi.waitFor(() => expect(get('dialog code')?.textContent).toBe('new-code'))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toEqual({
    action: 'invite',
    target: 'lab',
    csrf: 'token',
  })
  expect(get('dialog').textContent).toContain('/etc/runrs-runr/enrollment.code')
  expect(get('dialog').textContent).toContain('systemctl restart')
  expect(get('dialog').textContent).toContain('launchctl kickstart')
  const invited = { name: 'lab', enrollment: 'invited', enrollment_expires: '2026-03-01T10:15:00Z' }
  update({ ...page, Hosts: [invited, { name: 'other', enrollment: 'pending approval' }] })
  await nextTick()
  expect(get('tbody time').getAttribute('datetime')).toBe(invited.enrollment_expires)
  expect(get('tbody').textContent).toContain('Agentenprotokoll')
  expect(get('dialog button[aria-haspopup=dialog]')).toBeNull()
  const pending = { ...invited, enrollment: 'pending approval', key_sha256: 'new-key' }
  update({ ...page, Hosts: [pending] })
  await nextTick()
  expect(get('tbody button[aria-label="Host freigeben"]')).toBeTruthy()
  get('dialog button[aria-haspopup=dialog]').click()
  await nextTick()
  expect(get('dialog code').textContent).toBe('new-key')
  expect((get('dialog input[name=fingerprint]') as HTMLInputElement).value).toBe('')
  expect(useUI().invitation).toBeUndefined()
  expect(fetch).toHaveBeenCalledTimes(2)
  update({ ...page, Hosts: [expired] })
  await nextTick()
  expect(get('dialog')).toBeNull()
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
  const copyCode = get('dialog button[aria-label="Registrierungscode kopieren"]')
  const copyCommand = get('dialog button[aria-label="Befehl kopieren"]')
  for (const button of [copyCode, copyCommand]) {
    expect(button.querySelector('svg.icon')).toBeTruthy()
    expect(button.textContent?.trim()).toBe('')
    expect(button.title).toBe(button.getAttribute('aria-label'))
  }
  copyCode.click()
  await vi.waitFor(() =>
    expect(get('dialog [role=status]')?.textContent).toBe('Registrierungscode kopiert.'),
  )
  copyCommand.click()
  await vi.waitFor(() => expect(get('dialog [role=status]')?.textContent).toBe('Befehl kopiert.'))
  expect(writeText.mock.calls).toEqual([['test-code'], ['run-agent -data=/state']])

  writeText.mockRejectedValueOnce(new Error('Denied'))
  copyCode.click()
  await vi.waitFor(() =>
    expect(get('dialog [role=alert]')?.textContent).toBe('Kopiere den markierten Text manuell.'),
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
  const confirm = vi.fn().mockReturnValue(false)
  vi.stubGlobal('confirm', confirm)
  revoke.click()
  expect(confirm).toHaveBeenCalledWith('Zugriff für diesen Host entziehen?')
  expect(fetch).toHaveBeenCalledTimes(1)
  confirm.mockReturnValue(true)
  fetch.mockResolvedValueOnce(json({ Notice: 'Settings saved' }))
  revoke.click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({
    action: 'revoke',
    target: 'beta',
  })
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
  expect(get(`dialog time[datetime="${host.RunnerOfflineSince}"]`)).toBeTruthy()
  expect(get('dialog').textContent).toContain('Letzte Meldung vor 1 Min.')
  expect(fetch).toHaveBeenCalledTimes(1)
  update({
    ...page,
    Hosts: [{ ...host, Fresh: true, RunnerReportFresh: true, last_seen: new Date().toISOString() }],
  })
  await nextTick()
  expect(get('tbody time').textContent).toBe('gerade eben')
  expect(get('dialog').textContent).not.toContain('Seit')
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
  expect(get('dialog').textContent).toContain('v1')
  useUI().preference('lang', 'de')
  update({ ...page, Hosts: [{ ...host, Fresh: false, report: { resources: report.resources } }] })
  await nextTick()
  expect(get('h1').textContent).toBe('Hosts')
  expect(get('tbody [data-online=false]').textContent).toBe('Offline')
  expect(get('tbody code').textContent).toBe('unbekannt')
  expect(get('dialog').textContent).not.toContain('v1')
  update({ ...page, Hosts: null })
  await nextTick()
  expect(get('dialog')).toBeNull()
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
  expect(get('table:not([aria-label]) tbody').textContent).toContain('Next')
  expect(get('table:not([aria-label]) tbody').textContent).toContain('lab')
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
  expect(root.querySelectorAll('dialog [data-online=true]')).toHaveLength(2)
  useUI().preference('lang', 'de')
  update({ ...page, Hosts: [{ ...host, Fresh: false }] })
  await nextTick()
  expect(get('thead').textContent).toContain('Verbindung')
  expect(get('tbody [data-online=false]').textContent).toBe('Offline')
  expect(root.querySelectorAll('dialog [data-online=false]')).toHaveLength(2)
  expect(get('dialog').textContent).toContain('Zuletzt gemeldete Phase (läuft)')
  update({ ...page, Hosts: [{ ...host, RunnerReportFresh: false }] })
  await nextTick()
  expect(get('tbody [data-online=true]').textContent).toBe('Online')
  expect(root.querySelectorAll('dialog [data-online=false]')).toHaveLength(2)
  update({ ...page, Hosts: [host] })
  await nextTick()
  expect(root.querySelectorAll('dialog [data-online=true]')).toHaveLength(2)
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
  const term = Array.from(root.querySelectorAll('dialog dt')).find((dt) => dt.textContent === label)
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
  expect(get('dialog table').textContent).toContain('Local image unavailable')
  expect(get('dialog table').textContent).toContain('2.339.1')
  expect(get('dialog table').textContent).toContain('v2')
  expect(get('dialog table').textContent).not.toContain(image_id)
  const details = get('dialog details')
  expect(details.hasAttribute('open')).toBe(false)
  for (const value of [image, image_id, revision]) expect(details.textContent).toContain(value)
  get('dialog summary').click()
  useUI().preference('lang', 'de')
  update({ ...page, Hosts: [{ ...host, report: { ...host.report, resources: { parallel: 1 } } }] })
  await nextTick()
  expect(get('td[data-label="Runner-Slots"]').textContent).toBe('1')
  expect(reportValue('Runner-Slots')).toBe('1')
  expect(get('dialog details[open] summary').textContent).toBe('Technische Details')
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
  expect(get('dialog table').textContent).not.toContain('Image build')
  expect(get('dialog table').textContent).toContain('2.339.1')
  expect(get('dialog').textContent).toContain('swift')
  expect(get('dialog details')).toBeNull()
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
  expect(get('dialog').textContent).toContain('750 MB free')
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('dialog [title="8.543.210.000 B"]').textContent).toBe('8,5 GB')
  expect(reportValue('Verfügbarer RAM')).toBe('8,5 GB')
  expect(get('dialog').textContent).toContain('750 MB frei')
  const resources = { free_ram_bytes: 512_000_000, disks: [{ path: '/work', free_bytes: 0 }] }
  update({ ...page, Hosts: [{ ...host, report: { resources } }] })
  await nextTick()
  expect(reportValue('Verfügbarer RAM')).toBe('512 MB')
  expect(get('dialog').textContent).toContain('0 B frei')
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
  expect(get('dialog h2').textContent).toBe('Details (alpha)')
  expect(reportValue('CPU cores')).toBe('2')
  update({ ...page, Hosts: [pending, { ...host, Draining: true, report: { resources: { cpus: 4 } } }] })
  await nextTick()
  expect(reportValue('CPU cores')).toBe('4')
  expect(get('tbody tr:last-child button[value=revoke]').dataset.confirm).toBeTruthy()
  get('dialog button.plain').click()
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
  expect(get('dialog button[value=approve]').textContent).toBe('Host freigeben')
  expect(get('dialog code').textContent).toBe('abc')
  const input = get('dialog [name=fingerprint]') as HTMLInputElement
  expect(input.value).toBe('')
  input.value = 'abc'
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

it('displays job names as text, preserves filters on live updates and closes the stream on navigation', async () => {
  const { close, update } = mockLiveUpdates()
  const page = { ...base, Title: 'Job queue', Status: 'Queued', Jobs: null }
  const { router, fetch } = await open('/jobs?status=Queued', page)
  const input = get('input[name=organization]') as HTMLInputElement
  input.value = 'sample'
  input.dispatchEvent(new Event('input'))
  const job = { Name: 'Build <demo>', URL: 'https://github.com/', State: 'Queued', Waiting: {} }
  update({ ...page, Jobs: [job] })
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
  expect(get('#github dialog')).toBeNull()
  get('button[aria-label="Manage app (ci)"]').click()
  await nextTick()
  expect(get('dialog[open] h2').textContent).toBe('Manage app (ci)')
  expect(get('dialog a[href="/admin/configuration?app=ci"]')).toBeTruthy()
  expectExternalTarget('dialog a[href="https://github.com/apps/ci/installations/new"]')
  const table = get('#github table[aria-label="Organizations (ci)"]')
  expect(table.closest('dialog')).toBeNull()
  const cells = (selector: string) =>
    Array.from(table.querySelectorAll(selector), (cell) => cell.textContent)
  expect(cells('td')).toEqual(['alpha', 'alpha-runners', '1', 'beta', '—', '0'])
  useUI().preference('lang', 'de')
  await nextTick()
  expect(get('dialog h2').textContent).toBe('App verwalten (ci)')
  expect(cells('th')).toEqual(['Organisation', 'Runner-Gruppe', 'Ausgewählte Repositories'])
  get('dialog button[aria-label="Schließen"]').click()
  await nextTick()
  expect(get('dialog')).toBeNull()
  get('button[aria-label="App verwalten (new)"]').click()
  await nextTick()
  expect(get('dialog[open] a[href="/admin/configuration?app=new"]')).toBeTruthy()
  get('dialog').dispatchEvent(new Event('cancel', { cancelable: true }))
  await nextTick()
  expect(get('dialog')).toBeNull()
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
      get('dialog button[aria-label="Webhook-URL kopieren"]').click()
      await vi.waitFor(() => expect(get('dialog [role=status]')?.textContent).toBe('Webhook-URL kopiert.'))
    } else {
      expect(get('dialog .copyable-code')).toBeNull()
    }
    get('dialog button[aria-label="Schließen"]').click()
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
  const remove = get('dialog button[value="remove-app"]')
  expect(remove.textContent?.trim()).toBe('Remove from controller')
  expect(remove.querySelector('svg.icon path')).toBeTruthy()
  useUI().preference('lang', 'de')
  await nextTick()
  expect(remove.textContent?.trim()).toBe('Aus Controller entfernen')
  const confirm = vi.fn().mockReturnValue(false)
  vi.stubGlobal('confirm', confirm)
  remove.click()
  expect(confirm).toHaveBeenCalledWith(
    'Diese GitHub App aus dem Controller entfernen und die Verbindungen zu ihren Organisationen trennen?',
  )
  expect(fetch).toHaveBeenCalledTimes(1)
  confirm.mockReturnValue(true)
  fetch.mockResolvedValueOnce(json({ Notice: 'GitHub App removed from the controller' }))
  remove.click()
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  expect(Object.fromEntries(fetch.mock.calls[1][1].body)).toMatchObject({ action: 'remove-app', app: 'ci' })
})

it('opens separate GitHub App dialogs and discards credentials on cancel', async () => {
  await open('/admin/configuration?section=github', { ...base, Title: 'GitHub Apps' })
  const [importApp, createApp] = root.querySelectorAll<HTMLButtonElement>('#github .row button')
  expect(get('#github form')).toBeNull()
  importApp.click()
  await nextTick()
  const secret = get('dialog[open] textarea[name=private_key]') as HTMLTextAreaElement
  secret.value = 'private'
  get('dialog').dispatchEvent(new Event('cancel', { cancelable: true }))
  await nextTick()
  expect(get('dialog')).toBeNull()
  createApp.click()
  await nextTick()
  expect(get('dialog button[value=manifest]')).toBeTruthy()
  expect(get('textarea[name=private_key]')).toBeNull()
})

it('copies the displayed test workflow with the selected organization’s runner group and YAML indentation', async () => {
  await open('/admin/configuration?section=verify', {
    ...base,
    Title: 'Test workflow',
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
  expect(Object.fromEntries(new FormData(get('dialog form') as HTMLFormElement))).toEqual({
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
  get('dialog [name=remove]').click()
  const form = get('dialog form') as HTMLFormElement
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
  expect(get('dialog button[value=pilot]')).toBeNull()
  fetch.mockResolvedValueOnce(json({ Notice: 'Rejected' }, 400))
  get('dialog button[value=repository]').click()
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
