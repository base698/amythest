import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import test from 'node:test'
import { buildSync } from 'esbuild'
import { Children, createElement, isValidElement, type ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import type { StrandHistoryData, WorkTarget } from './StrandHistory.tsx'

const fixture = new URL('../../internal/strand/sessionview/testdata/history.json', import.meta.url)
const example = (): StrandHistoryData => JSON.parse(readFileSync(fixture, 'utf8'))

// Compile TSX and CSS in memory. Give mount.ts a synthetic page location.
const { outputFiles } = buildSync({
  stdin: {
    resolveDir: import.meta.dirname,
    contents: `export { StrandHistory } from './StrandHistory'
      export { readStrandHistory, StrandHistoryInspector } from './StrandHistoryInspector'`,
  },
  outdir: '.',
  bundle: true, platform: 'node', packages: 'external', jsx: 'automatic', write: false,
})
function components(pathname: string) {
  const mod = { exports: {} }
  const js = outputFiles.find(file => file.path.endsWith('.js'))!
  new Function('require', 'module', 'window', js.text)(createRequire(import.meta.url), mod, { location: { pathname } })
  return mod.exports as typeof import('./StrandHistory.tsx') & typeof import('./StrandHistoryInspector.tsx')
}
const panel = (pathname: string) => components(pathname).StrandHistory
function render(data: StrandHistoryData, pathname = '/notes/kanban/sample') {
  return renderToStaticMarkup(createElement(panel(pathname), { data, onOpenWork: () => assert.fail() }))
}

test('Go fixture keeps roles, resumed sessions, interruptions and original attribution inspectable', () => {
  const html = render(example())
  assert.match(html, /<section[^>]+aria-label="Session history for demo\/wg-7"/)
  assert.match(html, /Claude.*Current controller.*No Work session recorded/)
  assert.match(html, /Codex.*Former controller.*Member of <code>wg-7/)
  assert.equal(html.match(/codex:atlas/g)?.length, 1)
  assert.match(html, /Work session <code>resumed.*Work session <code>first/)
  assert.match(html, /2 runs · interrupted × 1, success × 1 · 3s recorded \(1 of 2 timed\)/)
  assert.match(html, /2 items · diff available · Work review/)
  assert.equal(html.match(/<details/g)?.length, 3)
  assert.equal(html.match(/<summary>/g)?.length, 3)
  assert.match(html, /interrupted.*Duration unknown.*success.*3s.*abandoned.*1m 31s/)
  assert.match(html, /<time dateTime="2026-04-03T12:00:00Z">2026-04-03 12:00:00 UTC/)
  assert.match(html, /Original project Tools.*Now Publishing/)
  assert.match(html, /Binding <code>b-first.*by owner.*Original Strand <code>wg-0.*build on lab/)
  const first = html.match(/<details[^>]*>.*?<\/details>/g)?.find(run => run.includes('<code>run-1</code>'))
  assert.match(first || '', /abandoned.*<\/summary>.*Original Strand <code>wg-0<\/code>/)
  assert.match(html, /Suggested.*Attachment <code>scan/)
  assert.match(html, /Work review through output version <code>4/)
  assert.match(html, /Filed separately.*Milestone <code>beta/)
  assert.equal(html.match(/>View diff</g)?.length, 1)
  assert.match(html, /href="\/notes\/api\/work\/media\/a{64}\?view=diff"/)
  assert.match(html, /href="\/notes\/api\/work\/snapshot\?run_id=run-1"/)
  assert.doesNotMatch(html, /approve|mark reviewed|assign agent/i)
  assert.match(outputFiles.find(f => f.path.endsWith('.css'))!.text, /:focus-visible/)
})

test('inspector reads only the selected view key and bead and checks the returned project identity', async () => {
  const { readStrandHistory, StrandHistoryInspector } = components('/notes/kanban/_strand')
  const project = 'desk & lab/α'
  const data = example()
  const response = { project, project_id: 'demo', history: data }
  const signal = new AbortController().signal
  const loading = renderToStaticMarkup(createElement(StrandHistoryInspector, { project, bead: 'wg-7' }))
  assert.match(loading, /role="status">Loading session history/)
  const result = await readStrandHistory(project, 'wg-7', signal, async (url, init) => {
    assert.equal(url, '/notes/kanban/api/strand/history?project=desk+%26+lab%2F%CE%B1&bead=wg-7')
    assert.equal(init?.method ?? 'GET', 'GET')
    assert.equal(init?.cache, 'no-store')
    assert.equal(init?.credentials, 'same-origin')
    assert.equal(init?.mode, 'same-origin')
    assert.equal(init?.redirect, 'error')
    assert.equal(init?.signal, signal)
    return Response.json(response)
  })
  assert.deepEqual(result, { result: response })
  for (const bad of [
    { ...response, project_id: 'wrong' }, { ...response, project: 'other' },
    { ...response, history: { ...data, bead: { project_id: 'demo', bead: 'wg-8' } } },
    { ...response, history: { ...data, sessions: null } },
  ]) {
    assert.deepEqual(await readStrandHistory(project, 'wg-7', signal, async () => Response.json(bad)),
      { error: 'Session history is unavailable.' })
  }
})

test('inspector hides unconfigured reads, redacts errors and never follows an unsafe mount', async () => {
  const { readStrandHistory } = components('/kanban/_strand')
  const signal = new AbortController().signal
  for (const status of [401, 403, 404, 503]) {
    const state = await readStrandHistory('desk', 'wg-7', signal, async () => new Response('/private/path', { status }))
    assert.deepEqual(state, status === 404 ? 'absent' : {
      error: status === 503 ? 'Session history is unavailable.' : 'Sign in again to read session history.',
    })
  }
  const unsafe = components('//evil/kanban/_strand')
  let calls = 0
  await unsafe.readStrandHistory('desk', 'wg-7', signal, async () => { calls++; return new Response() })
  assert.equal(calls, 0)
})

test('embedded mode only offers run snapshots with explicit Work link authorization', () => {
  const data = example()
  const History = panel('/notes/kanban/_strand')
  for (const workLinks of [undefined, false, true]) {
    const html = renderToStaticMarkup(createElement(History, { data, workLinks }))
    assert.doesNotMatch(html, /Back to Work|Open in Work/)
    assert.equal(html.includes('/notes/api/work/snapshot?run_id=run-1'), workLinks === true)
  }
})

test('summaries add only measured run durations and retain separate runs with the same outcome', () => {
  const data = example()
  const runs = data.sessions[1].work![0].runs
  runs[0].outcome = 'success'
  runs[0].duration_ms = 3_661_000
  const html = render(data)
  assert.match(html, /2 runs · success × 2 · 1h 1m 4s total run time/)
  assert.match(html, /1h 1m 1s/)
  assert.match(html, /1 item · includes suggestions/)
})

test('empty, binding-only and conflicting records retain context without inventing an active session', () => {
  const data = example()
  const empty = render({ bead: data.bead, sessions: [] })
  assert.match(empty, /No sessions are linked/)
  assert.match(empty, /Back to Work/)
  assert.doesNotMatch(empty, /<details|href=/)
  const work = data.sessions[1].work!
  work[1].runs = []
  work[0].runs = [{ run_id: 'no-end', binding_id: 'b-resumed', session_id: 'resumed', route_conflict: true, duration_ms: 0 }]
  data.filed = [{ source: 'filed', kind: 'message', id: 'memo', run_id: 'elsewhere', filed_by: 'owner', filing_version: 1 }]
  const html = render(data)
  assert.match(html, /b-first.*No runs recorded/)
  assert.match(html, /No outcome recorded.*0 ms.*Route omitted/)
  assert.match(html, /Source run <code>elsewhere/)
  assert.doesNotMatch(html, /run_id=elsewhere|running|working/i)
})

test('untrusted text stays text and Work links stay within the mount', () => {
  const data = example()
  const run = data.sessions[1].work![0].runs[0]
  data.sessions[1].title = '<img onerror=alert(1)>'
  run.run_id = 'r?/=&project=other#//example.test'
  run.evidence = [
    { source: 'exact', kind: 'commit', id: 'javascript:alert(1)', media_hash: '../secret' },
    { source: 'exact', kind: 'attachment', id: '//example.test', media_hash: 'a'.repeat(64) + '/../../x' },
    { source: 'exact', kind: 'message', id: '<script>', media_hash: 'f'.repeat(64) },
    { source: 'exact', kind: 'attachment', id: 'safe', media_hash: 'b'.repeat(64) },
  ]
  const html = render(data, '/kanban/demo')
  assert.match(html, /&lt;img onerror=alert\(1\)&gt;/)
  assert.match(html, /Diff unavailable/)
  assert.match(html, /href="\/api\/work\/media\/b{64}"/)
  assert.doesNotMatch(html, /<script|<img|\.\.\/secret|\/media\/f/)
  const links = Array.from(html.matchAll(/href="([^"]+)"/g), m => new URL(m[1], 'https://example.invalid'))
  assert.equal(links.length, 5)
  for (const url of links) {
    assert.equal(url.origin, 'https://example.invalid')
    assert.match(url.pathname, /^\/api\/work\/(snapshot|media\/[a-f0-9]{64})$/)
  }
  const snapshot = links.find(link => link.searchParams.get('run_id') === run.run_id)!
  assert.deepEqual([...snapshot.searchParams.keys()], ['run_id'])
  for (const prefix of ['//evil', '/a/..', '/a%2fb', '/a\\b', '/a?b']) {
    assert.doesNotMatch(render(data, prefix + '/kanban/demo'), /href=/)
  }
})

test('only explicit Work buttons pass the selected bead or the precise original run to the host', () => {
  const data = example()
  const calls: WorkTarget[] = []
  const panelTree = panel('/kanban')({ data, onOpenWork: target => calls.push(target) })
  // Follow the stateless component tree to exercise actual button handlers.
  function clickButtons(tree: ReactNode) {
    Children.forEach(tree, child => {
      if (!isValidElement<{ children?: ReactNode; onClick?: () => void; type?: string }>(child)) return
      if (child.type === 'button') {
        assert.equal(child.props.type, 'button')
        child.props.onClick!()
      } else if (typeof child.type === 'function') {
        clickButtons((child.type as (props: unknown) => ReactNode)(child.props))
      } else clickButtons(child.props.children)
    })
  }
  clickButtons(panelTree)
  assert.deepEqual(calls, [
    { bead: data.bead },
    { bead: data.bead, session_id: 'resumed', run_id: 'run-3' },
    { bead: data.bead, session_id: 'resumed', run_id: 'run-2' },
    { bead: data.bead, session_id: 'first', run_id: 'run-1' },
  ])
})
