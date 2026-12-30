import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { createRouter, type RouterHistory } from 'vue-router'
import { routes } from './routes'
import PrimeVue from 'primevue/config'
import App from './App.vue'

export function createControllerApp(history: RouterHistory) {
  const router = createRouter({ history, routes })
  const app = createApp(App)
    .use(createPinia())
    .use(router)
    .use(PrimeVue, {
      unstyled: true,
      pt: {
        tag: { root: 'tag' },
        // Keep the native checkmark and focus ring in both color schemes.
        checkbox: { root: 'checkbox', box: { hidden: true } },
      },
    })
  return { app, router }
}
