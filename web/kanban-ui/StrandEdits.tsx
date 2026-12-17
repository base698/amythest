import { useRef, useState } from 'react'
import { planStrandEdit, saveStrandEdit, type StrandEditsProps, type StrandSaved } from './strandEdits.ts'

export type { StrandEditSnapshot, StrandEditsProps, StrandSaved } from './strandEdits.ts'

// The parent owns the drafts and incoming snapshot. Only a verified readback
// can ask it to reconcile the exact objects submitted by this click.
export function StrandEdits(props: StrandEditsProps) {
  const { base, current, bead, draft, onSaved } = props
  const pending = useRef(false)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<(StrandSaved & { message: string })>()
  if (!bead || !draft || (!current?.canEdit && !base?.canEdit)) return null
  const plan = planStrandEdit(props)
  const problem = 'problem' in plan ? plan.problem : ''
  const error = failure && failure.base === base && failure.draft === draft && failure.bead === bead ? failure.message : ''

  async function save() {
    if (pending.current || problem || !draft || !base) return
    pending.current = true
    setBusy(true)
    setFailure(undefined)
    try {
      const result = await saveStrandEdit(props)
      onSaved(result.next, result.saved)
    } catch (e) {
      setFailure({ base, bead, draft, message: e instanceof Error ? e.message : 'Could not verify the save. Refresh before retrying.' })
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  return <div className="strand-actions" aria-busy={busy}>
    <button type="button" className="primary" disabled={busy || !!problem} onClick={save}>
      {busy ? 'Saving…' : 'Save bead'}
    </button>
    {error ? <span role="alert" className="form-error">{error}</span>
      : <span role="status">{problem || (busy ? 'Checking the saved bead…' : 'Saves only ' + bead + '.')}</span>}
  </div>
}
