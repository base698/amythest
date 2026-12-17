// What a card may say about the workspace picker's current pairing. Private
// draft text stays in the picker and is never copied here.
import {
  online, refKey, selected, spaceKey, type PickerView, type Ref, type Selection, type Space,
} from './strandPicker.ts'
import type { Catalog } from './strandPickerClient.ts'

export type Pairing = {
  revision: string; projects: Catalog['projects']; spaces: PickerView['spaces']
  space?: Space; online: boolean
  // Set only while the saved selection is verified and current.
  current?: { selection: Selection; title: string; beadTitle: string; beads: Ref[] }
  // A saved selection exists but its bead can no longer be verified.
  stale: boolean
}

export function pairing({ projects, spaces, view }: Catalog): Pairing {
  const selection = view && selected(view)
  const names = view?.current?.beads || []
  return {
    revision: view?.revision || '', projects, spaces, space: view?.space,
    online: !!view && online(view, view.space), stale: !!view?.current && !selection,
    current: selection && {
      selection, beads: names.map(b => b.ref),
      title: view!.graphs.find(e => refKey(e.graph) === refKey(selection.graph))?.title || selection.graph.bead,
      beadTitle: names.find(b => refKey(b.ref) === refKey(selection.bead))?.title || selection.bead.bead,
    },
  }
}

// An alias is only a navigation name. The catalog supplies the verified
// project ID, and an ID the page already holds must agree with it.
export function cardRef(p: Pairing, alias: string, bead: string, projectId?: string): Ref | undefined {
  const project = p.projects.find(x => x.alias === alias)
  if (!bead || !project || (projectId !== undefined && projectId !== project.project_id)) return
  return { project_id: project.project_id, bead }
}

export type Relation = 'selected' | 'inside' | 'outside'

export function relation(p: Pairing, ref: Ref): Relation {
  if (!p.current) return 'outside'
  if (refKey(p.current.selection.bead) === refKey(ref)) return 'selected'
  return p.current.beads.some(b => refKey(b) === refKey(ref)) ? 'inside' : 'outside'
}

// Identity of everything a route preview depends on.
export function selectionKey(s: Selection) {
  return JSON.stringify([s.revision, spaceKey(s.space), refKey(s.graph), refKey(s.bead)])
}
