<!-- A state's icon, with its word where there is one, and what it means on hover, focus and tap. -->
<!-- Tab closes the tooltip first: closed by losing focus, Vuetify would take focus back. -->
<template>
  <button ref="button" type="button" class="state" :class="{ bare: !word }" :style="{ '--tone': `rgb(var(--v-theme-${color}))` }"
    :aria-label="word ? `${word}. ${tip}` : tip" @click.stop="open = true" @focus="byKeyboard" @blur="open = false"
    @keydown.tab="open = false" @keydown.esc="open = false" @pointerenter="hover(true, $event)" @pointerleave="hover(false, $event)">
    <v-icon class="mark" :icon="icon" size="18" />
    <span v-if="word">{{ word }}</span>
    <v-tooltip v-model="open" eager activator="parent" :open-on-hover="false" :open-on-focus="false" :open-on-click="false"
      :text="tip" :aria-label="tip" location="top" max-width="300" />
  </button>
</template>

<script setup>
import { onBeforeUnmount, ref, watch } from 'vue';

defineProps({
  icon: { type: String, required: true },
  color: { type: String, required: true },
  word: { type: String, default: '' },
  tip: { type: String, required: true },
});
const open = ref(false);
const button = ref(null);
const byKeyboard = (event) => { if (event.target.matches(':focus-visible')) open.value = true; };
const hover = (to, event) => { if (event.pointerType !== 'touch') open.value = to; };
// A tapped button gets no focus in every browser, so no blur would close it.
const outside = (event) => { if (!button.value.contains(event.target)) open.value = false; };
const listen = (on) => document[on ? 'addEventListener' : 'removeEventListener']('pointerdown', outside, true);
watch(open, listen);
onBeforeUnmount(() => listen(false));
</script>

<style scoped>
.state {
  appearance: none; border: 0; margin: 0; font: inherit; font-size: 0.8125rem;
  display: inline-flex; align-items: center; gap: 4px; min-height: 24px; padding: 2px 10px 2px 8px; border-radius: 999px;
  line-height: 1.3; text-align: left; cursor: help;
  color: rgb(var(--v-theme-on-surface));
  background: color-mix(in srgb, var(--tone) 14%, transparent);
}
.state.bare { justify-content: center; min-width: 28px; min-height: 28px; padding: 0; }
.state:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); outline-offset: 1px; }
/* The theme's colour, moved towards the text colour so the icon stands out in both themes. */
.mark { color: color-mix(in srgb, var(--tone) 65%, rgb(var(--v-theme-on-surface))); }
</style>
