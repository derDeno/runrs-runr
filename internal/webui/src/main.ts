import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { createRouter, createWebHistory } from 'vue-router'
import { routes } from './routes'
import PrimeVue from 'primevue/config'
import App from './App.vue'
import './ui.css'

const router = createRouter({
  history: createWebHistory(),
  routes,
})
const app = createApp(App).use(createPinia()).use(router).use(PrimeVue, { unstyled: true })
router.isReady().then(() => app.mount('#app'))
