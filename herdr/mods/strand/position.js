// Only store navigation identifiers. A fresh authenticated list must supply
// the account-scoped project key before we can use a saved server position.
const keyOf = space => "strand:position:" + space;
const validKey = key => typeof key === "string" && /^[0-9a-f]{32}$/.test(key);
const field = s => typeof s === "string" && s.length <= 1024 ? s : "";
export function viewport(view) {
  if (!view || ![view.x,view.y,view.z].every(Number.isFinite) ||
      view.z < 0.04 || view.z > 2) return null;
  return { x:view.x, y:view.y, z:view.z };
}

export function readPosition(storage, space) {
  if (!space) return null;
  try {
    const entry = JSON.parse(storage.getItem(keyOf(space)));
    if (!entry || (!validKey(entry.key) && !field(entry.local))) return null;
    return { key:entry.key, reopen:entry.reopen === true, local:field(entry.local), scope:field(entry.scope), bead:field(entry.bead),
      // Older positions saved false even when the filter had never been used.
      activity:field(entry.activity), showDone:entry.showDone === true ? true : entry.hideDone === true ? false : undefined, view:viewport(entry.view) };
  } catch { return null; }
}

export function writePosition(storage, space, entry) {
  if (!space) return;
  try {
    const key = keyOf(space), old = storage.getItem(key);
    if (entry === null) {
      if (old) storage.removeItem(key);
      return;
    }
    if (!validKey(entry.key) && !field(entry.local)) return;
    const json = JSON.stringify({key:entry.key, reopen:entry.reopen === true, local:field(entry.local), scope:field(entry.scope),
      bead:field(entry.bead), activity:field(entry.activity), showDone:entry.showDone===true, hideDone:entry.showDone===false, view:viewport(entry.view)});
    if (old !== json) storage.setItem(key, json);
  } catch { /* Navigation works without persistent storage. */ }
}

export function restoredProject(list, entry) {
  if (!validKey(entry?.key)) return null;
  return list.projects?.find(p => list.keys?.[p] === entry.key) || null;
}

// Whether amy last said this Mac reads only Amythest. Keep it across windows
// and restarts, so a failed read can't fall back to Local Beads.
const REMOTE_ONLY = "strand:remote-only";
export function readRemoteOnly(storage) {
  try { return storage.getItem(REMOTE_ONLY) === "1"; } catch { return false; }
}

// Only a catalog that amy returned changes this. A missing client or a failed
// read leaves the last answer in place.
export function saveRemoteOnly(storage, data) {
  const on = data.remoteOnly === true;
  if (!on && data.missing) return readRemoteOnly(storage);
  try {
    if (on !== readRemoteOnly(storage)) storage.setItem(REMOTE_ONLY, on ? "1" : "0");
  } catch { /* This window still follows the answer. */ }
  return on;
}

// Keep each graph's viewport when the user opens another project from Browse.
export function projectPosition(storage, space, key) {
  if (!space || !validKey(key)) return null;
  const entry = readPosition(storage, space + ":project:" + key) || readPosition(storage, space);
  return entry?.key === key ? entry : null;
}
