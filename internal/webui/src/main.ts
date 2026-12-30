import { createWebHistory } from 'vue-router'
import { createControllerApp } from './createApp'
import './ui.css'

const { app, router } = createControllerApp(createWebHistory())
router.isReady().then(() => app.mount('#app'))
