import { nextTick, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useUI } from './store'
import type { Config } from './api'

function download(blob: Blob, filename: string) {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(blob)
  link.download = filename
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(link.href), 30000)
}

export function useController() {
  const ui = useUI()
  const route = useRoute()
  const router = useRouter()
  const failed = ref('')
  const connection = ref<'reconnecting' | 'stale'>()
  const version = ref(0)
  let stream: EventSource | undefined
  let clock: number | undefined
  let request: AbortController | undefined
  let cleaned = ''

  function stop() {
    ui.confirmation = undefined
    window.clearInterval(clock)
    request?.abort()
    stream?.close()
    stream = undefined
    connection.value = undefined
  }
  onUnmounted(stop)

  function live(view: string, query: URLSearchParams) {
    if (!['/overview', '/jobs', '/assignments', '/admin/hosts', '/runners'].includes(view)) return
    query.set('view', view)
    const source = new EventSource('/api/events?' + query)
    stream = source
    source.onopen = () => {
      if (source === stream) connection.value = undefined
    }
    source.onmessage = (e) => {
      if (source !== stream) return
      try {
        const snapshot = JSON.parse(e.data)
        if (!snapshot?.Title || snapshot.Title !== ui.page?.Title) {
          connection.value = 'stale'
          return
        }
        ui.page = snapshot
        connection.value = undefined
      } catch {
        // Keep the last good view and any open forms until a valid snapshot arrives.
        connection.value = 'stale'
      }
    }
    source.addEventListener('expired', () => {
      if (source === stream) void router.replace('/login')
    })
    source.onerror = () => {
      if (source !== stream) return
      connection.value = 'reconnecting'
      // A rejected reconnect (e.g. expired session) needs a normal status check.
      if (source.readyState === EventSource.CLOSED) void load()
    }
  }

  async function load() {
    stop()
    const current = new AbortController()
    request = current
    const path = route.path === '/' ? '/overview' : route.path
    const url = new URL(route.fullPath, location.origin)
    failed.value = ''
    ui.page = undefined
    ui.invitation = undefined
    ui.installer = undefined
    ui.busy = false
    version.value++
    try {
      const res = await fetch('/api' + path + url.search, { signal: current.signal })
      if (current.signal.aborted) return
      if (res.status === 401) return void router.replace('/login')
      if (!res.headers.get('Content-Type')?.includes('application/json')) {
        failed.value = (await res.text()).trim() || 'Could not load controller data.'
        return
      }
      const data = await res.json()
      if (current.signal.aborted) return
      if (data.Redirect) return void router.replace(data.Redirect)
      if (!data.Title) {
        failed.value = data.Notice || 'Could not load controller data.'
        return
      }
      ui.page = data
      if (data.Notice) ui.notify(data.Notice, data.NoticeError)
      const callback =
        path === '/admin/configuration' &&
        (url.searchParams.has('code') || url.searchParams.get('action') === 'manifest')
      if (url.searchParams.has('notice') || callback) {
        url.searchParams.delete('notice')
        if (callback) {
          url.search = '?section=github'
        }
        cleaned = url.pathname + url.search + url.hash
        await router.replace(cleaned)
      }
      if (current.signal.aborted) return
      // One clock keeps ages moving even when the event stream sends only keepalives.
      if (path === '/admin/hosts' || path === '/runners' || path === '/assignments') {
        const serverTime = Date.parse(res.headers.get('Date') ?? '')
        const offset = Number.isFinite(serverTime) ? serverTime - Date.now() : 0
        const tick = () => {
          ui.now = Date.now() + offset
        }
        tick()
        clock = window.setInterval(tick, 1000)
      }
      live(path, url.searchParams)
      await nextTick()
      if (route.hash) document.getElementById(route.hash.slice(1))?.scrollIntoView()
    } catch {
      if (!current.signal.aborted) failed.value = 'Could not load controller data.'
    }
  }

  watch(
    () => route.fullPath,
    (path) => {
      if (path === cleaned) {
        cleaned = ''
        return
      }
      ui.notice = undefined
      void load()
    },
    { immediate: true },
  )

  async function submit(event: SubmitEvent) {
    const form = event.target as HTMLFormElement
    // The action submit button shadows HTMLFormElement.action.
    const url = new URL(form.getAttribute('action')!, location.origin)
    // Only the explicit GitHub registration form leaves the application.
    if (url.origin === 'https://github.com' && form.elements.namedItem('manifest')) return
    event.preventDefault()
    if (ui.busy || ui.confirmation || !ui.page || url.origin !== location.origin) return
    const trigger = event.submitter
    const body = new URLSearchParams()
    for (const [key, value] of new FormData(form, trigger)) body.append(key, String(value))
    const question = trigger?.dataset.confirm
    if (trigger && question) {
      ui.confirmation = {
        label: trigger.ariaLabel || trigger.textContent?.trim() || ui.translate('Confirm'),
        subject: trigger.dataset.confirmSubject ?? '',
        question,
        accept() {
          // A live report can remove or disable a host action while the dialog is open.
          if (
            !trigger.isConnected ||
            trigger.matches(':disabled') ||
            trigger.dataset.confirm !== question
          ) {
            ui.notify('This action is no longer available.', true)
            return
          }
          return send(form, url, body)
        },
      }
      return
    }
    return send(form, url, body)
  }

  async function send(form: HTMLFormElement, url: URL, body: URLSearchParams) {
    if (ui.busy || !ui.page) return
    if (form.method === 'get') {
      await router.push({ path: url.pathname, query: Object.fromEntries(body) })
      return
    }
    if (ui.page.CSRF) body.set('csrf', ui.page.CSRF)
    if (url.pathname === '/admin/configuration') body.set('revision', String((ui.page as Config).Revision))
    const current = request!
    ui.busy = true
    try {
      const res = await fetch(
        '/api' +
          url.pathname +
          (url.pathname === '/admin/cache' ? new URL(route.fullPath, location.origin).search : ''),
        { method: 'POST', body, signal: current.signal },
      )
      if (current.signal.aborted) return
      if (res.status === 401 && route.path !== '/login') return void router.replace('/login')
      const file = res.headers.get('Content-Disposition')?.match(/filename="([^"]+)"/)
      if (res.ok && file) {
        download(await res.blob(), file[1])
        return
      }
      if (!res.headers.get('Content-Type')?.includes('application/json')) {
        ui.notify((await res.text()).trim() || 'Request failed.', true)
        return
      }
      const data = await res.json()
      if (current.signal.aborted) return
      if (data.Redirect) {
        if (route.path === '/setup' || data.Redirect.startsWith('https://')) location.replace(data.Redirect)
        else await router.replace(data.Redirect)
        return
      }
      if (data.Notice) ui.notify(data.Notice, !res.ok || data.NoticeError)
      if (res.ok && url.pathname === '/admin' && typeof data.Paused === 'boolean') {
        ui.page = { ...ui.page, Paused: data.Paused }
        ui.notice = undefined
      }
      if (!res.ok && data.Infrastructure && body.get('action') === 'infra-machine') ui.page = data
      if (data.InstallCommand) ui.installer = data
      if (data.Invitation) {
        ui.invitation = { host: body.get('target')!, Invitation: data.Invitation, Command: data.Command }
      }
      if ((url.pathname === '/admin/cache' && data.Title) || data.Manifest || data.Expired) ui.page = data
    } catch {
      if (!current.signal.aborted) ui.notify('Request failed.', true)
    } finally {
      if (!current.signal.aborted) ui.busy = false
    }
  }
  return { failed, connection, version, load, submit }
}
