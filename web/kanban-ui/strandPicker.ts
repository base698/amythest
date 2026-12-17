// Wire types shared with internal/strand/pairing. Keep identities structured,
// including in React keys and option values. Labels are only for display.
export type Ref = { project_id: string; bead: string }
export type Space = { machine: string; id: string }
export type Entry = {
  graph: Ref; title: string; available: boolean; paired: boolean
  pinned: boolean; launch: boolean; recent: number; stale: boolean
}
export type PickerView = {
  revision: string; space: Space; graphs: Entry[]
  current?: { graph: Ref; bead: Ref; draft: string; beads: { ref: Ref; title: string }[] }
  spaces: { space: Space; online: boolean }[]
}
export type Selection = { revision: string; space: Space; graph: Ref; bead: Ref }
export type Edit = { from: Selection; text: string }
export type Change = {
  revision: string; space: Space; graph: Ref; bead?: Ref
  op: 'select' | 'pin' | 'unpin' | 'prefer' | 'unprefer' | 'save' | 'unpair'
  save?: { graph: Ref; bead: Ref; text: string }
}
export type Intent = Selection & { override?: Space }
export type Route = { bead: Ref; strand: Ref; space: Space; rule: 'bead'; session_id: string }
export type Preview = Intent & {
  route: Route
  placement?: 'here' | 'preferred' | 'paired' | 'once'
  problem?: 'choose' | 'offline' | 'missing'
  choices?: Space[]
}
export type Jump = { selection: Selection; destination: Space; focus: (selection: Selection) => Promise<void> }
export type Group = 'Recent' | 'Pinned' | 'All graphs'

export const refKey = (ref: Ref) => JSON.stringify([ref.project_id, ref.bead])
export const spaceKey = (space: Space) => JSON.stringify([space.machine, space.id])
export const refLabel = (ref: Ref) => ref.project_id + ' / ' + ref.bead
export const spaceLabel = (space: Space) => space.id + ' on ' + space.machine

export function rows(view: PickerView, group: Group, query: string) {
  const search = query.trim().toLowerCase()
  const list = view.graphs.filter(e => (group === 'All graphs' || (group === 'Pinned' ? e.pinned : e.recent > 0)) &&
    [e.title, e.graph.project_id, e.graph.bead].some(value => value.toLowerCase().includes(search)))
  return group === 'Recent' ? list.sort((a, b) => a.recent - b.recent) : list
}

export function selected(view: PickerView): Selection | undefined {
  const c = view.current
  if (!c || c.graph.project_id !== c.bead.project_id ||
      !view.graphs.some(e => e.available && e.paired && !e.stale && refKey(e.graph) === refKey(c.graph)) ||
      !c.beads.some(b => refKey(b.ref) === refKey(c.bead))) return
  return { revision: view.revision, space: view.space, graph: c.graph, bead: c.bead }
}

export function sameSelection(a: Selection | undefined, b: Selection) {
  return !!a && a.revision === b.revision && spaceKey(a.space) === spaceKey(b.space) &&
    refKey(a.graph) === refKey(b.graph) && refKey(a.bead) === refKey(b.bead)
}

// A switch and its outgoing draft must succeed or fail together.
export function change(view: PickerView, edit: Edit | undefined, op: Change['op'], graph: Ref, bead?: Ref): Change {
  const request: Change = { revision: view.revision, space: view.space, op, graph }
  if (bead) request.bead = bead
  if (edit) {
    if (!sameSelection(selected(view), edit.from)) throw new Error('The selection changed.')
    request.save = { graph: edit.from.graph, bead: edit.from.bead, text: edit.text }
  }
  return request
}

export function online(view: Pick<PickerView, 'spaces'>, space: Space) {
  return view.spaces.some(d => d.online && spaceKey(d.space) === spaceKey(space))
}

export function canJump(view: PickerView, jump: Jump) {
  return sameSelection(selected(view), jump.selection) && view.space.machine === jump.destination.machine &&
    online(view, view.space) && online(view, jump.destination)
}

// The result must correspond to this exact preview, including a cleared
// override. A choice, missing destination or disconnected space is never ready.
export function matchesPreview(intent: Intent, p: Preview) {
  if (!sameSelection(p, intent) || p.route.rule !== 'bead' || p.route.session_id !== '' ||
      refKey(p.route.bead) !== refKey(intent.bead) || p.route.strand.project_id !== intent.graph.project_id ||
      !p.route.strand.bead || (p.problem && !['choose', 'offline', 'missing'].includes(p.problem))) return false
  if (intent.override) {
    return p.placement === 'once' && !!p.override && spaceKey(p.override) === spaceKey(intent.override) &&
      spaceKey(p.route.space) === spaceKey(intent.override)
  }
  return !p.override && (p.problem === 'choose' || p.placement === 'preferred' || p.placement === 'paired' ||
    (p.placement === 'here' && spaceKey(p.route.space) === spaceKey(intent.space)))
}
