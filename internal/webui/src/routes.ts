import Cache from './Cache.vue'
import Auth from './Auth.vue'
import Dashboard from './Dashboard.vue'
import Admin from './Admin.vue'
import Hosts from './Hosts.vue'
import History from './History.vue'
import Configuration from './Configuration.vue'

export const routes = [
  ...['/setup', '/login'].map((path) => ({ path, component: Auth })),
  ...['/', '/jobs', '/assignments', '/runners'].map((path) => ({ path, component: Dashboard })),
  ...['/admin', '/admin/appearance', '/admin/github', '/admin/audit', '/admin/limits'].map((path) => ({
    path,
    component: Admin,
  })),
  { path: '/admin/cache', component: Cache },
  { path: '/admin/hosts', component: Hosts },
  { path: '/admin/agents', redirect: '/admin/hosts' },
  { path: '/admin/runner', component: History },
  { path: '/admin/configuration', component: Configuration },
]
