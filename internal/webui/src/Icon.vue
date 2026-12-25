<script setup lang="ts">
defineProps<{ name: string }>()
</script>
<template>
  <svg
    class="icon"
    aria-hidden="true"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.8"
    stroke-linecap="round"
    stroke-linejoin="round"
  >
    <template v-if="name === 'grid'">
      <path d="M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z" />
    </template>
    <template v-if="name === 'jobs'"><path d="M9 5h12M9 12h12M9 19h12M3 5h1M3 12h1M3 19h1" /></template>
    <template v-if="name === 'play' || name === 'pause'">
      <circle cx="12" cy="12" r="9" />
      <path v-if="name === 'play'" d="m10 8 6 4-6 4z" />
      <path v-else d="M10 9v6m4-6v6" />
    </template>
    <template v-if="name === 'terminal'">
      <rect x="2" y="4" width="20" height="16" rx="2" />
      <path d="m6 9 3 3-3 3m6 0h5" />
    </template>
    <template v-if="name === 'server'">
      <rect x="2" y="3" width="20" height="7" rx="2" />
      <rect x="2" y="14" width="20" height="7" rx="2" />
      <path d="M6 6.5h1M6 17.5h1" />
    </template>
    <template v-if="name === 'history'"><path d="M3 4v6h6M3 10a9 9 0 1 1 2 8M12 7v5l3 2" /></template>
    <template v-if="name === 'sliders'">
      <path d="M3 7h4m4 0h10M3 17h10m4 0h4" />
      <circle cx="9" cy="7" r="2" />
      <circle cx="15" cy="17" r="2" />
    </template>
    <template v-if="name === 'branch'">
      <circle cx="6" cy="5" r="2.5" />
      <circle cx="6" cy="19" r="2.5" />
      <circle cx="18" cy="5" r="2.5" />
      <path d="M6 8v8m12-8q0 5-6 5t-6 3" />
    </template>
    <template v-if="name === 'clock'">
      <circle cx="12" cy="12" r="9" />
      <path d="M12 7v5l3 2" />
    </template>
    <template v-if="name === 'globe'">
      <circle cx="12" cy="12" r="9.5" />
      <ellipse cx="12" cy="12" rx="4" ry="9.5" />
      <path d="M3 12h18" />
    </template>
    <template v-if="name === 'sun'">
      <circle cx="12" cy="12" r="4" />
      <path d="M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1 1m12 12 1 1M5 19l1-1M18 6l1-1" />
    </template>
    <template v-if="name === 'layers'">
      <path d="m2 8 10-5 10 5-10 5zM2 12l10 5 10-5M2 16l10 5 10-5" />
    </template>
    <template v-if="name === 'box'"><path d="m3 7 9-5 9 5v10l-9 5-9-5zm0 0 9 5 9-5m-9 5v10" /></template>
    <template v-if="name === 'logout'"><path d="M10 3H4v18h6m-1-9h12m-5-5 5 5-5 5" /></template>
    <template v-if="name === 'menu'"><path d="M3 5h18M3 12h18M3 19h18" /></template>
    <template v-if="name === 'arrow'"><path d="M4 12h16m-6-6 6 6-6 6" /></template>
    <template v-if="name === 'plus'"><path d="M12 5v14M5 12h14" /></template>
    <template v-if="name === 'copy'">
      <rect x="8" y="8" width="13" height="13" rx="2" />
      <path d="M15 5V4a2 2 0 0 0-2-2H4a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h1" />
    </template>
    <template v-if="name === 'edit'"><path d="m15 5 4 4M4 20l5-1L21 7l-4-4L5 15z" /></template>
    <template v-if="name === 'trash'">
      <path d="M3 6h18M9 6V3h6v3M5 6l1 15h12l1-15M10 10v7m4-7v7" />
    </template>
    <template v-if="name === 'download'"><path d="M12 3v12m-5-5 5 5 5-5M4 16v5h16v-5" /></template>
    <template v-if="name === 'external-link'">
      <path d="M14 3h7v7m0-7L10 14M10 5H5a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-5" />
    </template>
    <template v-if="name === 'eye'">
      <path d="M2 12Q12 -3 22 12 12 27 2 12Z" />
      <circle cx="12" cy="12" r="3" />
    </template>
    <template v-if="name === 'user'">
      <circle cx="12" cy="8" r="4" />
      <path d="M4 21q0-6 8-6t8 6" />
    </template>
    <template v-if="name === 'lock'">
      <rect x="4" y="10" width="16" height="11" rx="2" />
      <path d="M7 10V7a5 5 0 0 1 10 0v3M12 15v2" />
    </template>
    <template v-if="name === 'check'">
      <circle cx="12" cy="12" r="9" />
      <path d="m8 12 3 3 5-6" />
    </template>
    <template v-if="name === 'warning'">
      <circle cx="12" cy="12" r="9" />
      <path d="M12 7v6m0 3h.01" />
    </template>
    <template v-if="name === 'close'"><path d="m6 6 12 12M18 6 6 18" /></template>
  </svg>
</template>
