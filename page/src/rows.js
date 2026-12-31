// A press on a row's own buttons, links and fields is theirs, and one that ends a selection of text
// is not a press on the row.
const OWN = 'a, button, input, select, textarea, label, .v-selection-control';

export const ownPress = (event) => Boolean(event.target.closest(OWN) || String(window.getSelection()));
