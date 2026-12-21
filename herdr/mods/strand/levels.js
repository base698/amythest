// Containment is independent of Herdr sessions. Both clients receive the
// server's computed counts, including direct tasks and blocked branches.
export function childLevels(level) {
  switch (level) {
    case "area": return ["project"];
    case "project": return ["task", "strand"];
    case "strand": return ["task"];
    case "task": return [];
    default: return ["area"];
  }
}

// An open project can sit under a migrated, archived area. Only stored
// statuses restrict creation, never the rolled-up Done or Blocked column.
export function restrictedParent(byID, id) {
  let held;
  for (let i=0; id && i<byID.size; i++) {
    const n = byID.get(id);
    if (!n) break;
    if (["deferred", "closed", "discarded"].includes(n.status)) held = n;
    id = n.parent;
  }
  return held;
}

export function restrictionText(n) {
  if (n.status === "closed") return n.title + " is closed. Reopen the " + n.level + " to resume work.";
  if (n.status === "discarded") return n.title + " is discarded. Restore the " + n.level + " to resume work.";
  const state = n.level === "area" ? "archived" : "deferred";
  return n.title + " is " + state + ". Set the " + n.level + " to Ready to resume work.";
}

export function statusText(column, active, blocked) {
  const label = {in_progress:"Working",working:"Working",verify:"Review",review:"Review",
    done:"Done",blocked:"Blocked",discarded:"Discarded",ready:"Ready",triage:"Triage",backlog:"Backlog"}[column] || "Open";
  return [label, active && active + " working", blocked && blocked + " blocked"].filter(Boolean).join(" · ");
}

export function atLevel(all, owner, expanded, direct) {
  const byID = new Map(all.map(n => [n.id,n]));
  return all.filter(n => {
    if (n.id === owner || n.status === "discarded") return false;
    if (direct && (n.level !== "task" || n.parent !== owner)) return false;
    let parent = n.parent;
    for (let i=0; i<=byID.size; i++) {
      if (!parent || !byID.has(parent)) return !owner;
      if (parent === owner) return true;
      if (!expanded || byID.get(parent).status === "discarded") return false;
      parent = byID.get(parent).parent;
    }
    return false;
  });
}
