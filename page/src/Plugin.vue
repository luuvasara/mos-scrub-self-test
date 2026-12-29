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
        <div v-for="p in status.pools" :key="p.name" class="item">
          <v-icon :icon="icon(p.level)" :color="colour(p.level)" size="20" />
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
        <div v-for="d in status.disks" :key="d.key" class="item">
          <v-icon :icon="icon(d.level)" :color="colour(d.level)" size="20" />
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
const icon = (level) => ({ error: 'mdi-close-circle', warning: 'mdi-alert', ok: 'mdi-check-circle' }[level] || 'mdi-information-outline');
const colour = (level) => ({ error: 'error', warning: 'warning', ok: 'success' }[level] || 'info');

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
.item {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: 8px 12px;
  padding: 8px 0;
  border-bottom: 1px solid rgba(var(--v-border-color), var(--v-border-opacity));
}
.act { display: flex; align-items: center; gap: 4px; }
.what { flex: 1 1 14rem; min-width: 0; line-height: 1.45; overflow-wrap: anywhere; }
</style>
