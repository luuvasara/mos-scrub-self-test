<!-- Regular reading of pools and disks, with what each one said. -->
<template>
  <v-container class="pa-0">
    <v-alert v-if="error" type="error" class="mb-4" closable @click:close="error = ''">{{ error }}</v-alert>
    <v-alert v-if="message" type="info" class="mb-4" closable @click:close="message = ''">{{ message }}</v-alert>

    <v-alert v-for="n in status?.notes" :key="n" type="warning" variant="tonal" class="mb-4">{{ n }}</v-alert>

    <v-card v-if="status" class="mb-4">
      <v-card-title>Pools</v-card-title>
      <v-card-text>
        <p class="mb-2">{{ status.now_running || 'Nothing is being read now.' }}</p>
        <p v-if="!status.pools?.length">No ZFS or Btrfs pool found here, so there is nothing to scrub.</p>
        <ul v-if="status.pools?.length" class="legend" aria-label="What the icons mean">
          <li v-for="l in legend(status.pools)" :key="l.word"><v-icon :icon="l.icon" :style="{ color: `color-mix(in srgb, rgb(var(--v-theme-${l.color})) 65%, rgb(var(--v-theme-on-surface)))` }" size="18" />{{ l.word }}</li>
        </ul>
        <div v-for="p in status.pools" :key="p.name" class="item" :data-row-action="p.can_start && !busy ? '' : null"
          @click="ask($event, p)">
          <State :icon="look(p.level).icon" :color="look(p.level).color" :tip="`${look(p.level).word}: ${look(p.level).means}`" />
          <div class="what">
            <div><strong>{{ p.name }}</strong> · {{ p.kind }} · {{ p.scheduled_by }}</div>
            <div>{{ p.result }}</div>
            <div v-if="p.todo">What to do: {{ p.todo }}</div>
          </div>
          <div v-if="p.can_start" class="act">
            <v-btn size="small" variant="tonal" :loading="busy" @click="act('scrub', p.name)">Scrub now</v-btn>
            <Help :text="p.hint" />
          </div>
        </div>
      </v-card-text>
    </v-card>

    <v-card v-if="status" class="mb-4">
      <v-card-title class="d-flex align-center ga-1">Disk self-tests
        <Help text="A self-test is run by the drive itself. Short: a few minutes. Long: reads the whole disk, many hours on a large one. The disk stays usable, only slower." />
      </v-card-title>
      <v-card-text>
        <p v-if="!status.disks?.length">No disk found that could test itself.</p>
        <ul v-if="status.disks?.length" class="legend" aria-label="What the icons mean">
          <li v-for="l in legend(status.disks)" :key="l.word"><v-icon :icon="l.icon" :style="{ color: `color-mix(in srgb, rgb(var(--v-theme-${l.color})) 65%, rgb(var(--v-theme-on-surface)))` }" size="18" />{{ l.word }}</li>
        </ul>
        <div v-for="d in status.disks" :key="d.key" class="item" :data-row-action="d.can_test && !busy ? '' : null"
          @click="ask($event, d)">
          <State :icon="look(d.level).icon" :color="look(d.level).color" :tip="`${look(d.level).word}: ${look(d.level).means}`" />
          <div class="what">
            <div><strong>{{ d.model }} {{ d.serial }}</strong> · currently /dev/{{ d.dev }}</div>
            <div>{{ d.result }}</div>
            <div v-if="d.todo">What to do: {{ d.todo }}</div>
          </div>
          <div v-if="d.can_test" class="act">
            <v-btn size="small" variant="tonal" :loading="busy" @click="act('test-short', d.key)">Short test now</v-btn>
            <Help :text="d.hint" />
          </div>
        </div>
      </v-card-text>
    </v-card>

    <v-dialog :model-value="Boolean(asking)" max-width="420" aria-label="Start now" @update:model-value="asking = null">
      <v-card v-if="asking">
        <v-card-title class="text-wrap">{{ asking.title }}</v-card-title>
        <v-card-text>{{ asking.hint }}</v-card-text>
        <v-card-actions>
          <v-spacer />
          <v-btn variant="text" @click="asking = null">Cancel</v-btn>
          <v-btn color="primary" variant="flat" @click="start">{{ asking.button }}</v-btn>
        </v-card-actions>
      </v-card>
    </v-dialog>

    <template v-if="settings">
      <v-card class="mb-4">
        <v-card-title>Schedule</v-card-title>
        <v-card-text>
          <Field v-slot="{ note }" id="f-scrub" label="Scrub ZFS pools" note="A scrub reads all data and checks it against its checksums, so damage is found while a good copy may still exist. ex. every month. Btrfs pools are scheduled on MOS's own Pools page; here their results are only read.">
            <v-select id="f-scrub" v-model="settings.scrub" :items="scrubs" variant="outlined" density="compact" hide-details :aria-describedby="note" />
          </Field>
          <Field v-slot="{ note }" id="f-short" label="Short self-test" :note="shortNote(settings)">
            <v-select id="f-short" v-model="settings.short" :items="shorts" variant="outlined" density="compact" hide-details :aria-describedby="note" />
          </Field>
          <Field v-slot="{ note }" id="f-long" label="Long self-test" note="Off by default. It reads the whole surface: hours per disk, ex. 7 hours for 4 TB, one disk at a time.">
            <v-select id="f-long" v-model="settings.long" :items="longs" variant="outlined" density="compact" hide-details :aria-describedby="note" />
          </Field>
          <Field v-slot="{ note }" id="f-hour" label="Start at" note="24-hour clock, server time, ex. 02:00. Pick hours when nobody uses the server.">
            <v-text-field id="f-hour" v-model.trim="settings.start" placeholder="02:00" maxlength="5" variant="outlined" density="compact" hide-details :aria-describedby="note" />
          </Field>
          <Field v-slot="{ note }" id="f-asleep" label="Leave sleeping disks asleep" note="On: a disk that is spun down is skipped and tried again the next night. Off: it is woken when its test is due.">
            <v-switch id="f-asleep" v-model="settings.leave_asleep" color="primary" hide-details density="compact" :aria-describedby="note" />
          </Field>
          <p class="text-caption text-medium-emphasis mt-3">One thing at a time: nothing starts while a scrub, resilver, balance, parity check, SnapRAID run or another self-test goes on, or if it would not end before a planned switch-off.</p>
        </v-card-text>
      </v-card>
      <div class="d-flex flex-wrap align-center ga-3 mb-4">
        <v-btn color="primary" :loading="busy" :disabled="busy || !edited" @click="save">Save and apply</v-btn>
        <span class="text-medium-emphasis">{{ edited ? 'Changes are not saved yet.' : 'Writes the settings to the flash drive and sets the schedule.' }}</span>
      </div>
    </template>
  </v-container>
</template>

<script setup>
import { computed, onMounted, ref } from 'vue';
import { getSettings, program, saveSettings } from './api.js';
import Field from './Field.vue';
import Help from './Help.vue';
import { ownPress } from './rows.js';
import State from './State.vue';
import { load, save as store } from './form.js';
import { shortNote } from './notes.js';

const scrubs = [{ value: 0, title: 'Off' }, { value: 1, title: 'Every month' }, { value: 2, title: 'Every 2 months' }, { value: 3, title: 'Every 3 months' }];
const shorts = [{ value: 0, title: 'Off' }, { value: 1, title: 'Every week' }, { value: 2, title: 'Every 2 weeks' }];
const longs = [{ value: 0, title: 'Off' }, { value: 1, title: 'Every month' }, { value: 3, title: 'Every 3 months' }, { value: 6, title: 'Every 6 months' }];
const status = ref(null);
const settings = ref(null);
const saved = ref('');
const busy = ref(false);
const error = ref('');
const message = ref('');
const edited = computed(() => JSON.stringify(settings.value) !== saved.value);
const LOOKS = {
  error: { word: 'Problem', icon: 'mdi-close-circle', color: 'error', means: 'the last result reports a fault. The row says what to do.' },
  warning: { word: 'Needs a look', icon: 'mdi-alert', color: 'warning', means: 'the last result is not a clean pass. The row says why.' },
  ok: { word: 'Fine', icon: 'mdi-check-circle', color: 'success', means: 'the last scrub or self-test passed.' },
  info: { word: 'Note', icon: 'mdi-information-outline', color: 'info', means: 'no pass or fail to report, ex. never run, running now, or the disk cannot be asked.' },
};
const look = (level) => LOOKS[level] || LOOKS.info;
// Only the states that are in the list, the worst first.
const legend = (rows) => Object.values(LOOKS).filter((l) => rows.some((r) => look(r.level) === l));
const asking = ref(null);
// A press on a row asks first: a scrub or a test is a long job to start by a stray press.
const ask = (event, row) => {
  if (ownPress(event) || !event.currentTarget.hasAttribute('data-row-action')) return;
  asking.value = row.name
    ? { what: 'scrub', which: row.name, title: `Scrub ${row.name} now?`, hint: row.hint, button: 'Scrub now' }
    : { what: 'test-short', which: row.key, title: `Short self-test of ${row.model} ${row.serial} now?`, hint: row.hint, button: 'Short test now' };
};
const start = () => {
  const { what, which } = asking.value;
  asking.value = null;
  return act(what, which);
};

const attempt = async (fn) => {
  error.value = '';
  message.value = '';
  busy.value = true;
  try {
    await fn();
  } catch (e) {
    error.value = e.message;
  } finally {
    busy.value = false;
  }
};
const refresh = async () => { status.value = await program('status'); };
const act = (what, which) => attempt(async () => {
  await program(what, which);
  await refresh();
});
const save = () => attempt(async () => {
  saved.value = await store(settings.value, saveSettings, () => program('schedule'));
  message.value = 'Saved.';
  await refresh();
});
onMounted(() => attempt(async () => {
  settings.value = await load(getSettings);
  saved.value = JSON.stringify(settings.value);
  await refresh();
}));
</script>

<style scoped>
/* Text in a tinted box: the tint, border and icon carry the colour, the words are read like any other. */
:deep(.v-alert--variant-tonal .v-alert__content) { color: rgb(var(--v-theme-on-surface)); }
.item {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: 8px 12px;
  padding: 8px 4px;
  border-bottom: 1px solid rgba(var(--v-border-color), var(--v-border-opacity));
}
.legend { display: flex; flex-wrap: wrap; gap: 4px 16px; list-style: none; padding: 0; margin: 0 0 8px; font-size: 0.8125rem; }
.legend li { display: inline-flex; align-items: center; gap: 4px; }
/* Every second row has a shade of its own, which hover stands out from. */
.item:where(:nth-child(even of .item)) { background: rgba(var(--v-theme-on-surface), 0.04); }
.item[data-row-action]:hover, .item[data-row-action]:focus-within { background: rgba(var(--v-theme-on-surface), 0.09); }
.item[data-row-action] { cursor: pointer; }
.item[data-row-action]:has(:focus-visible) { outline: 2px solid rgb(var(--v-theme-primary)); outline-offset: -2px; }
.act { display: flex; align-items: center; gap: 4px; }
.what { flex: 1 1 14rem; min-width: 0; line-height: 1.45; overflow-wrap: anywhere; }
</style>
