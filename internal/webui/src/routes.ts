import Auth from './Auth.vue'
import Dashboard from './Dashboard.vue'
import Admin from './Admin.vue'
import Hosts from './Hosts.vue'
import Agents from './Agents.vue'
import History from './History.vue'
import Configuration from './Configuration.vue'

export const routes = [
  ...['/setup', '/login'].map((path) => ({ path, component: Auth })),
  ...['/', '/jobs', '/assignments'].map((path) => ({ path, component: Dashboard })),
  ...[
    '/admin',
    '/admin/appearance',
    '/admin/github',
    '/admin/audit',
    '/admin/limits',
    '/admin/scheduling',
  ].map((path) => ({ path, component: Admin })),
  { path: '/admin/hosts', component: Hosts },
  { path: '/admin/agents', component: Agents },
  { path: '/admin/runner', component: History },
  { path: '/admin/configuration', component: Configuration },
]
