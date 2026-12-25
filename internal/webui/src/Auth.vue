<script setup lang="ts">
import { ref, onMounted } from 'vue'
import Button from 'primevue/button'
import { useUI, t } from './store'
import Icon from './Icon.vue'
import Preferences from './Preferences.vue'
import type { Login } from './api'

const { page } = defineProps<{ page: Login }>()
const ui = useUI()
const setup = page.Title !== 'Sign in'
const visible = ref<Record<string, boolean>>({})
const password = ref<HTMLInputElement[]>([])
onMounted(() => {
  if (!setup) password.value[0]?.focus()
})
</script>
<template>
  <main class="auth">
    <div class="art">
      <span class="brand">
        <img src="/assets/mark.svg" alt="" width="34" height="34" />
        runrs-runr
      </span>
      <img class="diagram" src="/assets/cluster.svg" alt="" />
      <span class="caption">GitHub Actions &nbsp; / &nbsp; Runner Controller</span>
    </div>
    <div class="entry">
      <Preferences />
      <div class="auth-body">
        <img src="/assets/mark.svg" width="52" height="52" alt="runrs-runr" />
        <h1>{{ t(page.Title) }}</h1>
        <template v-if="page.Expired">
          <h2>{{ t('Setup window closed') }}</h2>
          <p>{{ t('Restart the controller to open a new 15-minute window.') }}</p>
        </template>
        <template v-else>
          <p v-if="setup">
            {{ t('Choose a password for') }}
            <strong>admin</strong>
            ({{ t('minimum characters') }}: {{ page.MinPassword }}).
          </p>
          <p v-else>{{ t('Use your administrator account to manage runners.') }}</p>
          <form method="post" :action="setup ? '/setup' : '/login'">
            <input v-if="setup" hidden name="username" value="admin" autocomplete="username" />
            <label v-else>
              {{ t('Username') }}
              <span class="input">
                <Icon name="user" />
                <input name="username" value="admin" autocomplete="username" required />
              </span>
            </label>
            <template v-for="name in setup ? ['password', 'confirmation'] : ['password']" :key="name">
              <label :for="name">{{ t(name === 'password' ? 'Password' : 'Repeat password') }}</label>
              <span class="input">
                <Icon name="lock" />
                <input
                  ref="password"
                  :id="name"
                  :name="name"
                  :type="visible[name] ? 'text' : 'password'"
                  :minlength="page.MinPassword"
                  :maxlength="setup ? 1024 : undefined"
                  :autocomplete="setup ? 'new-password' : 'current-password'"
                  required
                />
                <button
                  type="button"
                  class="plain"
                  data-reveal
                  :aria-pressed="!!visible[name]"
                  :aria-label="t('Show password')"
                  @click="visible[name] = !visible[name]"
                >
                  <Icon name="eye" />
                </button>
              </span>
            </template>
            <Button type="submit" :disabled="ui.busy">
              {{ t(setup ? 'Create account' : 'Sign in') }}
              <Icon name="arrow" />
            </Button>
          </form>
          <p v-if="setup" class="timer">
            <Icon name="clock" />
            {{ t('Time left for setup') }} {{ page.Minutes }} min
          </p>
        </template>
      </div>
    </div>
  </main>
</template>
