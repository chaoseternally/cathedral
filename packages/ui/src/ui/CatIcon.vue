<script setup lang="ts">
export type CatIconName =
  | 'chat'
  | 'files'
  | 'git'
  | 'branch'
  | 'terminal'
  | 'settings'
  | 'search'
  | 'plus'
  | 'close'
  | 'check'
  | 'warn'
  | 'error'
  | 'info'
  | 'copy'
  | 'eye'
  | 'eye-off'
  | 'sun'
  | 'moon'
  | 'play'
  | 'stop'
  | 'refresh'
  | 'sparkles'
  | 'shield'
  | 'chevron-down'
  | 'chevron-right'
  | 'arrow-left'
  | 'arrow-right'
  | 'split'
  | 'sliders'
  | 'folder'
  | 'file-code'
  | 'file-text'
  | 'message-square'
  | 'pencil'
  | 'globe'
  | 'bot'
  | 'clock'
  | 'layers'
  | 'paperclip'
  | 'at'
  | 'send'
  | 'palette'
  | 'plug'
  | 'users'
  | 'database'
  | 'trash'
  | 'history'
  | 'command';

withDefaults(
  defineProps<{
    name: CatIconName;
    size?: number;
  }>(),
  {
    size: 15,
  },
);
</script>

<template>
  <svg
    class="cat-icon"
    :width="size"
    :height="size"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    stroke-width="1.45"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
  >
    <template v-if="name === 'chat'">
      <path d="M2.5 3.5h11a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1H6.5l-3 2.5v-2.5h-1a1 1 0 0 1-1-1v-6a1 1 0 0 1 1-1Z" />
    </template>
    <template v-else-if="name === 'files'">
      <path d="M2.5 3.5h4l1.5 1.5h5.5a1 1 0 0 1 1 1v6.5a1 1 0 0 1-1 1h-11a1 1 0 0 1-1-1v-8a1 1 0 0 1 1-1Z" />
    </template>
    <template v-else-if="name === 'git'">
      <circle cx="4.5" cy="3.5" r="1.75" />
      <circle cx="4.5" cy="12.5" r="1.75" />
      <circle cx="11.5" cy="6.5" r="1.75" />
      <path d="M4.5 5.25v5.5M6.25 6.5h3.5" />
    </template>
    <template v-else-if="name === 'branch'">
      <circle cx="4.5" cy="3.5" r="1.5" />
      <circle cx="4.5" cy="12.5" r="1.5" />
      <circle cx="11.5" cy="5.5" r="1.5" />
      <path d="M4.5 5v6M11.5 7v1.5a2 2 0 0 1-2 2h-5" />
    </template>
    <template v-else-if="name === 'terminal'">
      <rect x="2" y="2.5" width="12" height="11" rx="1.75" />
      <path d="m4.75 6.25 2.25 1.75-2.25 1.75M8.25 9.75h3" />
    </template>
    <template v-else-if="name === 'settings'">
      <!-- Real cog (Feather settings, 24-grid scaled into 16): the previous
           circle-with-spokes read as a sun, not a gear. -->
      <g transform="translate(1.33 1.33) scale(0.5556)" stroke-width="2.6">
        <circle cx="12" cy="12" r="3" />
        <path
          d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.604.852.997 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"
        />
      </g>
    </template>
    <template v-else-if="name === 'search'">
      <circle cx="7" cy="7" r="4.5" />
      <path d="m10.5 10.5 3 3" />
    </template>
    <template v-else-if="name === 'plus'">
      <path d="M8 3v10M3 8h10" />
    </template>
    <template v-else-if="name === 'close'">
      <path d="m4 4 8 8M12 4l-8 8" />
    </template>
    <template v-else-if="name === 'check'">
      <path d="m3.25 8.5 3 3 6.5-6.75" />
    </template>
    <template v-else-if="name === 'warn'">
      <path d="M8 2.5 14 13H2L8 2.5Z" />
      <path d="M8 6.5v3M8 11.25h.01" />
    </template>
    <template v-else-if="name === 'error'">
      <circle cx="8" cy="8" r="5.75" />
      <path d="m5.75 5.75 4.5 4.5M10.25 5.75l-4.5 4.5" />
    </template>
    <template v-else-if="name === 'info'">
      <circle cx="8" cy="8" r="5.75" />
      <path d="M8 7.25v3.5M8 5h.01" />
    </template>
    <template v-else-if="name === 'copy'">
      <rect x="5.5" y="5.5" width="8" height="8" rx="1.25" />
      <path d="M10.5 5.5V3.75a1.25 1.25 0 0 0-1.25-1.25H3.75A1.25 1.25 0 0 0 2.5 3.75v5.5a1.25 1.25 0 0 0 1.25 1.25H5.5" />
    </template>
    <template v-else-if="name === 'eye'">
      <path d="M1.75 8S4 4 8 4s6.25 4 6.25 4-2.25 4-6.25 4S1.75 8 1.75 8Z" />
      <circle cx="8" cy="8" r="1.75" />
    </template>
    <template v-else-if="name === 'eye-off'">
      <path d="M2.25 2.25 13.75 13.75M6.5 4.2A6.5 6.5 0 0 1 8 4c4 0 6.25 4 6.25 4a11 11 0 0 1-2.1 2.55M4.1 5.6A10.7 10.7 0 0 0 1.75 8S4 12 8 12c.78 0 1.5-.14 2.15-.38" />
    </template>
    <template v-else-if="name === 'sun'">
      <circle cx="8" cy="8" r="2.75" />
      <path d="M8 1.75v1.5M8 12.75v1.5M1.75 8h1.5M12.75 8h1.5M3.58 3.58l1.06 1.06M11.36 11.36l1.06 1.06M12.42 3.58l-1.06 1.06M4.64 11.36l-1.06 1.06" />
    </template>
    <template v-else-if="name === 'moon'">
      <path d="M13 9.75A5.25 5.25 0 0 1 6.25 3a5.5 5.5 0 1 0 6.75 6.75Z" />
    </template>
    <template v-else-if="name === 'play'">
      <path d="m4.75 3.25 8 4.75-8 4.75v-9.5Z" />
    </template>
    <template v-else-if="name === 'stop'">
      <rect x="4" y="4" width="8" height="8" rx="1.25" />
    </template>
    <template v-else-if="name === 'refresh'">
      <path d="M13.25 8a5.25 5.25 0 1 1-1.4-3.55M13.25 2.75v2.75H10.5" />
    </template>
    <template v-else-if="name === 'sparkles'">
      <path d="M8 2.25 9.2 6.8 13.75 8 9.2 9.2 8 13.75 6.8 9.2 2.25 8 6.8 6.8 8 2.25Z" />
    </template>
    <template v-else-if="name === 'shield'">
      <path d="M8 2.25 13 4.2v3.6c0 3.05-2.1 5.05-5 5.95-2.9-.9-5-2.9-5-5.95V4.2L8 2.25Z" />
    </template>
    <template v-else-if="name === 'chevron-down'">
      <path d="m4 6 4 4 4-4" />
    </template>
    <template v-else-if="name === 'chevron-right'">
      <path d="m6 4 4 4-4 4" />
    </template>
    <template v-else-if="name === 'arrow-left'">
      <path d="M12.5 8h-9M7 4.25 3.25 8 7 11.75" />
    </template>
    <template v-else-if="name === 'arrow-right'">
      <path d="M3.5 8h9M9 4.25 12.75 8 9 11.75" />
    </template>
    <template v-else-if="name === 'split'">
      <rect x="2" y="2.5" width="12" height="11" rx="1.5" />
      <path d="M8 2.5v11" />
    </template>
    <template v-else-if="name === 'sliders'">
      <path d="M2.5 4.5h11M2.5 8h11M2.5 11.5h11" />
      <circle cx="5.5" cy="4.5" r="1.25" fill="var(--ds-bg-elev)" />
      <circle cx="10.5" cy="8" r="1.25" fill="var(--ds-bg-elev)" />
      <circle cx="6.5" cy="11.5" r="1.25" fill="var(--ds-bg-elev)" />
    </template>
    <template v-else-if="name === 'folder'">
      <path d="M2 4a1 1 0 0 1 1-1h3.2l1.3 1.5H13a1 1 0 0 1 1 1v6.5a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V4Z" />
    </template>
    <template v-else-if="name === 'file-code'">
      <path d="M4 2.25h5.25L12.5 5.5v8.25a.75.75 0 0 1-.75.75H4a.75.75 0 0 1-.75-.75V3A.75.75 0 0 1 4 2.25Z" />
      <path d="m6.5 8.5-1.25 1.25L6.5 11M9.5 8.5l1.25 1.25L9.5 11" />
    </template>
    <template v-else-if="name === 'file-text'">
      <path d="M4 2.25h5.25L12.5 5.5v8.25a.75.75 0 0 1-.75.75H4a.75.75 0 0 1-.75-.75V3A.75.75 0 0 1 4 2.25Z" />
      <path d="M6 7.25h4M6 9.5h4M6 11.75h2.5" />
    </template>
    <template v-else-if="name === 'message-square'">
      <path d="M2.5 3.25h11a.75.75 0 0 1 .75.75v6.25a.75.75 0 0 1-.75.75H6.5l-3 2.5v-2.5h-1a.75.75 0 0 1-.75-.75V4a.75.75 0 0 1 .75-.75Z" />
    </template>
    <template v-else-if="name === 'pencil'">
      <path d="m9.75 3.25 3 3M3 13l.75-3 6.5-6.5a1.4 1.4 0 0 1 2 0l.25.25a1.4 1.4 0 0 1 0 2L6 12.25 3 13Z" />
    </template>
    <template v-else-if="name === 'globe'">
      <circle cx="8" cy="8" r="5.75" />
      <path d="M2.5 8h11M8 2.25c1.6 1.55 2.3 3.55 2.3 5.75S9.6 12.2 8 13.75C6.4 12.2 5.7 10.2 5.7 8S6.4 3.8 8 2.25Z" />
    </template>
    <template v-else-if="name === 'bot'">
      <rect x="3" y="5" width="10" height="7.5" rx="1.75" />
      <path d="M8 2.5V5M5.5 8.25h.01M10.5 8.25h.01M6 11h4" />
    </template>
    <template v-else-if="name === 'clock'">
      <circle cx="8" cy="8" r="5.75" />
      <path d="M8 4.75V8l2.25 1.5" />
    </template>
    <template v-else-if="name === 'paperclip'">
      <!-- Inset: the outer arc bulges to y≈16.2 in the 16-grid, so the bottom
           was clipped by the viewBox at any display size. -->
      <g transform="translate(0.85 0.3) scale(0.9)" stroke-width="1.6">
        <path d="m10.9 4.55-4.3 4.3a2.05 2.05 0 0 0 2.9 2.9l4.5-4.5a3.35 3.35 0 0 0-4.74-4.74l-5.7 5.7a4.7 4.7 0 0 0 6.65 6.65l4.2-4.2" />
      </g>
    </template>
    <template v-else-if="name === 'at'">
      <circle cx="8" cy="8" r="2.25" />
      <path d="M10.25 5.75v3.1a1.8 1.8 0 0 0 3.6 0V8a5.85 5.85 0 1 0-2.3 4.67" />
    </template>
    <template v-else-if="name === 'send'">
      <path d="M8 13V3.5M4.25 7.25 8 3.5l3.75 3.75" />
    </template>
    <template v-else-if="name === 'layers'">
      <path d="M8 2.5 13.75 5.5 8 8.5 2.25 5.5 8 2.5Z" />
      <path d="M2.25 8.25 8 11.25l5.75-3M2.25 10.75 8 13.75l5.75-3" />
    </template>
    <template v-else-if="name === 'palette'">
      <path d="M8 2.25c-3.2 0-5.75 2.2-5.75 5.35 0 2.6 1.9 4.15 3.9 4.15.85 0 1.35-.5 1.35-1.2 0-.45-.2-.7-.2-1.1 0-.6.5-1.05 1.2-1.05h1.15c2.1 0 3.6-1.55 3.6-3.5 0-1.9-2.3-2.65-5.25-2.65Z" />
      <circle cx="5.25" cy="6" r=".8" />
      <circle cx="8" cy="4.75" r=".8" />
      <circle cx="10.9" cy="6.1" r=".8" />
    </template>
    <template v-else-if="name === 'plug'">
      <path d="M6 2.5v3M10 2.5v3M4.5 5.5h7v2a3.5 3.5 0 0 1-7 0v-2ZM8 11v2.5" />
    </template>
    <template v-else-if="name === 'users'">
      <circle cx="6" cy="5.5" r="2.25" />
      <path d="M2.25 13c0-2.1 1.7-3.5 3.75-3.5S9.75 10.9 9.75 13" />
      <path d="M10.25 3.6a2.1 2.1 0 0 1 0 3.8M11.5 9.85c1.4.3 2.25 1.45 2.25 3.15" />
    </template>
    <template v-else-if="name === 'database'">
      <ellipse cx="8" cy="4" rx="5" ry="2" />
      <path d="M3 4v8c0 1.1 2.25 2 5 2s5-.9 5-2V4M3 8c0 1.1 2.25 2 5 2s5-.9 5-2" />
    </template>
    <template v-else-if="name === 'trash'">
      <path d="M2.75 4.25h10.5M6 4.25V2.75h4v1.5M4.25 4.25l.65 9a1 1 0 0 0 1 .92h4.2a1 1 0 0 0 1-.92l.65-9" />
    </template>
    <template v-else-if="name === 'history'">
      <path d="M3.25 8a4.75 4.75 0 1 1 1.4 3.35M3 8.5V5.5M3 8.5h2.75" />
      <path d="M8 5.25V8l2 1.5" />
    </template>
    <template v-else-if="name === 'command'">
      <path d="M5.5 5.5H4a1.5 1.5 0 1 1 1.5-1.5v8A1.5 1.5 0 1 1 4 10.5h8a1.5 1.5 0 1 1-1.5 1.5V4A1.5 1.5 0 1 1 12 5.5H5.5Z" />
    </template>
  </svg>
</template>

<style scoped>
.cat-icon {
  display: inline-block;
  flex: none;
  vertical-align: middle;
}
</style>
