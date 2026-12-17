import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { CardIcon } from './CardSignals'
import { addIssue, issuesIn, issueSummary, parseIssue, removeIssue } from './externalLinks.ts'
import './ExternalIssues.css'

type Props = {
  text: string
  saved?: string // the stored description, to mark links that only exist in a draft
  limit?: number // the server's description limit in bytes
  readOnly?: string // why links can't change here
  onChange?: (description: string) => void // updates the draft; the normal Save publishes it
  onStart?: () => void // opens the editor, where links can be added
  summary?: { title: string; status: string }
}

function Copy({ value, label, name }: { value: string; label: string; name: string }) {
  const [state, setState] = useState<'copied' | 'manual'>()
  return <>
    <button type="button" className="quiet" aria-label={name} title={value} onClick={async () => {
      try {
        await navigator.clipboard.writeText(value)
        setState('copied')
      } catch { setState('manual') }
    }}>{state === 'copied' ? 'Copied' : label}</button>
    <span className="visually-hidden" role="status">{state === 'copied' ? 'Copied' : ''}</span>
    {state === 'manual' && <textarea readOnly autoFocus rows={value.split('\n').length} aria-label={name + ' manually'}
      value={value} onFocus={event => event.target.select()} />}
  </>
}

export function ExternalIssues({ text, saved = text, limit, readOnly, onChange, onStart, summary }: Props) {
  const id = useId()
  const input = useRef<HTMLInputElement>(null)
  const [value, setValue] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const issues = useMemo(() => issuesIn(text), [text])
  const stored = useMemo(() => new Set(issuesIn(saved).map(issue => issue.id)), [saved])
  const change = readOnly ? undefined : onChange
  const typed = value.trim() ? parseIssue(value) : undefined

  // In the card form, Save must not quietly drop an address still in the box.
  useEffect(() => input.current?.setCustomValidity(value.trim() ? 'Choose Add link or clear this address before saving.' : ''))

  function add() {
    if (!change) return
    const result = addIssue(text, value, limit)
    setNotice('')
    if ('problem' in result) return setError(result.problem)
    change(result.description)
    setValue('')
    setError('')
    setNotice(result.issue.label + ' added to the draft. Save to keep it.')
    input.current?.focus()
  }

  return <section className="external-issues" aria-labelledby={id + 'title'}>
    <header>
      <h3 id={id + 'title'}>External issues{issues.length > 0 && ` (${issues.length})`}</h3>
      {onStart && !readOnly && <button type="button" className="quiet" onClick={onStart}><CardIcon name="link" size={14} />Link issue</button>}
      {summary && issues.length > 0 && <Copy key={issueSummary(summary.title, summary.status, issues)} label="Copy summary"
        name="Copy summary" value={issueSummary(summary.title, summary.status, issues)} />}
    </header>
    {issues.length > 0 ? <ul>{issues.map(issue => {
      const without = change && removeIssue(text, issue.id)
      return <li key={issue.id}>
        <div>
          <a href={issue.url} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer">{issue.label} ↗</a>
          <small>{issue.host}{!stored.has(issue.id) && <b> · Not saved</b>}</small>
        </div>
        <Copy value={issue.url} label="Copy link" name={'Copy link to ' + issue.label} />
        {without !== undefined && <button type="button" className="icon-button" aria-label={'Remove link to ' + issue.label} onClick={() => {
          change!(without)
          setError('')
          setNotice(issue.label + ' removed from the draft.')
          input.current?.focus()
        }}><CardIcon name="close" size={14} /></button>}
      </li>
    })}</ul> : <p>No external issues linked.</p>}
    {readOnly && <p className="external-issues-locked">{readOnly}</p>}
    {change && <div className="external-issues-add">
      <label htmlFor={id + 'url'}>Issue address</label>
      <div>
        <input ref={input} id={id + 'url'} type="text" inputMode="url" autoComplete="off" autoCapitalize="none" spellCheck={false}
          placeholder="https://" value={value} aria-invalid={!!error} aria-describedby={id + 'hint'}
          onChange={event => { setValue(event.target.value); setError(''); setNotice('') }}
          onKeyDown={event => {
            if (event.key !== 'Enter' || event.nativeEvent.isComposing) return
            // Enter adds the link. It must not save the surrounding card.
            event.preventDefault()
            event.stopPropagation()
            add()
          }} />
        <button type="button" className="quiet" disabled={!value.trim()} onClick={add}>Add link</button>
      </div>
      <p id={id + 'hint'}>{error ? <span role="alert">{error}</span>
        : typed && 'issue' in typed ? `${typed.issue.label} on ${typed.issue.host}`
        : 'GitHub, Azure DevOps or Jira, on any domain. Only the link is stored. Nothing is sent to that site.'}</p>
      <p role="status">{notice}</p>
    </div>}
  </section>
}
