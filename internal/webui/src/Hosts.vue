<script setup lang="ts">
import ActionButton from './ActionButton.vue'
import { useUI, t } from './store'
import type { Admin } from './api'
import Icon from './Icon.vue'
import HostReport from './HostReport.vue'

defineProps<{ page: Admin }>()
const ui = useUI()
</script>
<template>
  <RouterLink v-if="page.Managed" class="button" to="/admin/configuration?section=hosts">
    {{ t('Configure a host') }}
    <Icon name="arrow" />
  </RouterLink>
  <section>
    <h2>{{ t('Host enrollment') }}</h2>
    <template v-if="ui.invitation">
      <p>
        {{ t('Enrollment code') }}
        <code>{{ ui.invitation.Invitation }}</code>
      </p>
      <p>{{ t('Invitation expires in 15 minutes. Transfer the code securely to the host.') }}</p>
      <p>
        {{ t('Save the code in the enrollment file on the Linux host and run') }}
        <code>{{ ui.invitation.Command }}</code>
        .
      </p>
    </template>
    <form v-if="page.HasHosts" class="inline" method="post" action="/admin">
      <label>
        {{ t('Host name') }}
        <input name="target" pattern="[a-z0-9][a-z0-9\-]{0,47}" required />
      </label>
      <ActionButton name="action" value="invite">{{ t('Create invitation') }}</ActionButton>
    </form>
    <p v-else>{{ t('The host listener is disabled.') }}</p>
  </section>
  <article v-for="host in page.Hosts" :key="host.name">
    <h3>{{ host.name }}</h3>
    <p class="items">
      <span>{{ t(host.enrollment) }}</span>
      <span v-if="host.Draining">{{ t('Draining') }}</span>
      <template v-if="host.last_seen">
        <span>{{ t('Last contact') }} {{ host.last_seen }}</span>
        <span v-if="!host.Fresh">{{ t('Offline or stale') }}</span>
      </template>
    </p>
    <HostReport v-if="host.report" :report="host.report" />
    <template v-if="host.enrollment === 'pending approval'">
      <p>
        {{ t('Reported fingerprint') }}
        <code>{{ host.key_sha256 }}</code>
      </p>
      <form class="inline" method="post" action="/admin">
        <input type="hidden" name="target" :value="host.name" />
        <label>
          {{ t('Fingerprint from the host') }}
          <input name="fingerprint" required />
        </label>
        <ActionButton name="action" value="approve">{{ t('Approve host') }}</ActionButton>
      </form>
    </template>
    <form v-if="host.enrollment === 'enrolled'" class="inline" method="post" action="/admin">
      <input type="hidden" name="target" :value="host.name" />
      <ActionButton name="action" :value="host.Draining ? 'accept jobs' : 'drain'">
        {{ t(host.Draining ? 'Accept new jobs' : 'Drain host') }}
      </ActionButton>
    </form>
    <form
      v-if="
        host.enrollment !== 'revoked' &&
        (host.Draining || ['invited', 'pending approval'].includes(host.enrollment))
      "
      class="inline"
      method="post"
      action="/admin"
    >
      <input type="hidden" name="target" :value="host.name" />
      <ActionButton name="action" value="revoke" :data-confirm="t('Revoke access for this host?')">
        {{ t('Revoke host access') }}
      </ActionButton>
    </form>
  </article>
  <section v-if="page.HasHosts && !page.Hosts?.length">{{ t('No hosts registered.') }}</section>
</template>
