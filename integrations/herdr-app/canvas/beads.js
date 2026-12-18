// Capture the terminal before splitting the pane. A recycled address is a
// different session. A title or a workspace name cannot identify a bead.
export function sourcePane(here, panes, terminals) {
  const siblings = here?.tab && panes.filter(p => p.tab === here.tab && p.terminal);
  const address = here?.terminal || panes.find(p => p.pane === here?.pane)?.terminal || here?.agent ||
    (siblings?.length === 1 ? siblings[0].terminal : null);
  if (!address) return null;
  const live = terminals.filter(t => t.address === address && t.state === "live");
  if (live.length !== 1 || !live[0].created_ms) return null;
  const t = live[0];
  return { address, created: t.created_ms, provider: t.report?.session_id || t.report?.sessionId || "" };
}

export function projectBeads(data, project, key) {
  if (!key || data.viewer !== "amythest" || data.project !== project ||
      data.keys?.[project] !== key || !Array.isArray(data.nodes))
    throw new Error("Project or sign-in changed. Reopen Attach to bead.");
  return data.nodes.filter(n => n.id && n.title && n.column !== "done")
    .map(n => ({project, key, bead:n.id, title:n.title}));
}

export function suggestedTarget(items, suggestion) {
  const found = items.filter(t => t.project === suggestion?.project && t.bead === suggestion.bead &&
    (!suggestion.key || suggestion.key === t.key));
  return found.length === 1 ? found[0] : null;
}
