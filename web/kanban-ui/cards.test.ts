import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import test from 'node:test'
import { buildSync } from 'esbuild'
import { createElement, type ComponentProps, type KeyboardEvent, type ReactElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import type { Card } from './BoardView.tsx'
import type { CardSection } from './CardSections.tsx'

// Node strips types in .ts, but cannot import TSX or CSS directly. Compile only
// the local components in memory and share React with the static renderer.
const bundle = buildSync({
  stdin: {
    resolveDir: import.meta.dirname,
    contents: `export { CardEditor } from './App'
      export { BoardView } from './BoardView'
      export { CardSections } from './CardSections'
      export { WorkContext } from './Work'`,
  },
  platform: 'node', packages: 'external', bundle: true, write: false, jsx: 'automatic', loader: { '.css': 'empty' },
})
const components = { exports: {} }
new Function('require', 'module', bundle.outputFiles[0].text)(createRequire(import.meta.url), components)
const { CardEditor, BoardView, CardSections, WorkContext } = components.exports as
  typeof import('./App.tsx') & typeof import('./BoardView.tsx') & typeof import('./CardSections.tsx') & typeof import('./Work.tsx')

const date = '2026-02-02T12:00:00Z'
const card: Card = {
  id: 'card_a', title: 'Test fixture', priority: 'p1', status: 'verify', createdAt: date, updatedAt: date,
  labels: ['test'], description: '## Scope\n' + 'a'.repeat(4600) + '\n\n- [x] Parent\n  - [ ] **Child**\n~~~\n' + 'b'.repeat(4300) + '\n- [ ] Example\n~~~',
  attachments: [{ id: 'a1', filename: 'notes.txt', size: 8, contentType: 'text/plain', createdAt: date }],
  comments: Array.from({ length: 12 }, (_, id) => ({ id: String(id), author: 'Test', body: 'Note #' + id, createdAt: date })),
}
const noop = () => {}
const props: ComponentProps<typeof CardEditor> = {
  card, board: 'sample', agents: { agents: [], default: '' }, busy: false, error: '', moveBoards: [],
  onSave: async () => true, onClose: noop, onClearError: noop, onCardChange: noop,
  onUpload: async () => assert.fail(), onComment: async () => true,
}

test('compact cards keep actions contextual and report the same progress as the full Markdown reader', () => {
  const board = renderToStaticMarkup(createElement(BoardView, {
    cards: [card], onFocus: noop, onOpen: noop, onBlockedChange: noop, onMove: noop,
  }))
  assert.match(board, /Actions for Test fixture" aria-expanded="false"/)
  assert.doesNotMatch(board, /card-move|card-block-toggle|<select|Example/)
  const reader = renderToStaticMarkup(createElement(CardEditor, props))
  for (const html of [board, reader]) {
    assert.match(html, /<progress aria-label="Checklist" max="2" value="1"/)
    assert.match(html, /<b>Next<\/b> Child/)
  }
  assert.doesNotMatch(reader, /title-input|editor-fields|card-tab-work/)
  assert.match(reader, /<pre><code>b{4300}\n- \[ \] Example/)
  assert.match(reader, /card-tab-details" aria-controls="card-panel-details" aria-selected="true"/)
  assert.match(reader, /id="card-panel-canvas" role="tabpanel" aria-labelledby="card-tab-canvas" hidden/)
  assert.match(reader, /href="\/kanban\/api\/boards\/sample\/cards\/card_a\/attachments\/a1"/)
  assert.match(reader, /Attach file/)
  assert.match(reader, /Add comment/)
  assert.match(reader, /Load more comments \(2 remaining\)/)
  assert.ok(reader.indexOf('Note #11') < reader.indexOf('Note #10'))
})

test('child counts stay separate from Markdown progress in both card sizes', () => {
  for (const description of [card.description, '', 'Plain text']) {
    for (const total of [0, 5]) {
      const linked = { ...card, description, childProgress: { completed: total ? 3 : 0, total } }
      const compact = renderToStaticMarkup(createElement(BoardView, {
        cards: [linked], onFocus: noop, onOpen: noop, onBlockedChange: noop, onMove: noop,
      }))
      const expanded = renderToStaticMarkup(createElement(CardEditor, { ...props, card: linked }))
      for (const html of [compact, expanded]) {
        assert.equal(html.includes('<progress aria-label="Child beads" max="5" value="3"'), total > 0)
        assert.equal(html.includes('Child beads'), total > 0)
        assert.equal(html.includes('<progress aria-label="Checklist" max="2" value="1"'), description === card.description)
      }
      if (description === 'Plain text') assert.match(compact, /Plain text/)
    }
  }
})

test('the Work tab and review evidence are available together when Work is enabled', () => {
  const value = {
    data: { projects: [], slots: [], machines: [], runs: [], sessions: [], documents: [], artifacts: [] },
    inbox: [{ card_id: card.id, reason: 'needs-review', output_count: 1, preview: 'Check this output', outcome: 'success',
      session_id: 's', subject: 'run', agent: 'agent', collector: 'local', project: 'test', run_id: 'r', finished_at: date, title: 'Trial', version: '2' }],
    refresh: async () => {},
  }
  const reader = renderToStaticMarkup(createElement(WorkContext.Provider, { value }, createElement(CardEditor, props)))
  assert.match(reader, /card-tab-work" aria-controls="card-panel-work" aria-selected="false"/)
  assert.match(reader, /id="card-panel-work" role="tabpanel" aria-labelledby="card-tab-work" hidden/)
  assert.match(reader, /Check this output/)
  assert.match(reader, /Review output/)
  assert.doesNotMatch(reader, /Review shown output/)
})

test('tab arrows wrap, skip unavailable Work and return focus to the selected tab', () => {
  for (const workEnabled of [false, true]) {
    const selected: CardSection[] = [], focused: string[] = []
    const tabs = CardSections({ selected: 'details', workEnabled, cardId: card.id, disabled: false, onSelect: key => selected.push(key) })
    const buttons = tabs.props.children as ReactElement<{ onKeyDown(event: KeyboardEvent): void }>[]
    const press = (index: number, key: string) => buttons[index].props.onKeyDown({
      key, preventDefault: noop,
      currentTarget: { ownerDocument: { getElementById: (id: string) => ({ focus: () => focused.push(id) }) } },
    } as unknown as KeyboardEvent)
    press(0, 'ArrowLeft')
    press(0, 'ArrowRight')
    press(1, 'Home')
    press(0, 'End')
    press(buttons.length - 1, 'ArrowRight')
    press(0, 'Tab')
    assert.deepEqual(selected, ['canvas', workEnabled ? 'work' : 'canvas', 'details', 'canvas', 'details'])
    assert.deepEqual(focused, selected.map(key => 'card-tab-' + key))
  }
})

test('read-only cards keep links, comments and progress without mutation controls', () => {
  const reader = renderToStaticMarkup(createElement(CardEditor, {
    ...props, readOnly: true, onUpload: undefined, onComment: undefined, openOnBoardHref: '/notes/kanban/sample#card-card_a',
  }))
  assert.match(reader, /href="\/notes\/kanban\/sample#card-card_a"/)
  assert.match(reader, /Download notes.txt/)
  assert.match(reader, /Note #11/)
  assert.match(reader, /disabled="" type="checkbox"/)
  assert.doesNotMatch(reader, /Edit card|Attach file|Add comment/)
})

test('phone styles constrain long content and keep the active section and upload usable', () => {
  const styles = readFileSync(new URL('./cards.css', import.meta.url), 'utf8')
  const phone = styles.slice(styles.indexOf('@media (max-width:540px)'))
  assert.match(phone, /\.modal\.card-editor\s*\{[^}]*height:100dvh/)
  assert.match(phone, /\.card-editor > header \.header-actions\s*\{[^}]*max-width:100%[^}]*flex-wrap:wrap/)
  assert.match(phone, /\.card-story \.attachment-upload\s*\{[^}]*grid-template-columns:minmax\(0,1fr\)/)
  assert.match(phone, /@media \(max-width:380px\)[\s\S]*\.card-sections button > svg\s*\{[^}]*display:none/)
  assert.match(styles, /\.card-overview\[hidden\]\s*\{[^}]*display:none/)
  assert.match(styles, /\.card-editor \.description-preview\s*\{[^}]*max-height:none/)
  assert.match(styles, /\.modal\.card-editor\s*\{[^}]*overflow-wrap:anywhere/)
})

test('pending card mutations disable tabs, checklist, posting, upload and closing', () => {
  const reader = renderToStaticMarkup(createElement(CardEditor, { ...props, busy: true }))
  assert.match(reader, /disabled="" aria-label="Close"/)
  assert.match(reader, /card-tab-canvas[^>]*disabled=""/)
  assert.match(reader, /disabled="" type="checkbox"/)
  assert.match(reader, /class="attach-file" disabled=""/)
  assert.match(reader, /aria-label="Add comment" disabled=""/)
})
