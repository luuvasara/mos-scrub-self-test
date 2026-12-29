// Texts that depend on what is set.

// Says what a short test does to a sleeping disk with the switch as it is.
export function shortNote(settings) {
  const sleeping = settings.leave_asleep
    ? 'A sleeping disk is not woken: its test waits for a night when it is awake.'
    : 'A sleeping disk is woken when its test is due.';
  return `Off by default. Weekly finds a failing drive early. ${sleeping}`;
}
