import assert from 'node:assert/strict'
import test from 'node:test'
import { dailyNotes, loopSections } from './focusNoteData.ts'

test('daily links are unique existing notes in reverse calendar order', () => {
  const slugs = ['Daily-Notes/2025-04-19', 'Daily-Notes/2026-04-18', 'Other/2025-04-17',
    'Daily-Notes/index', 'Daily-Notes/2026-04-18', 'Daily-Notes/2026-04-18/more']
  assert.deepEqual(dailyNotes(slugs.map(slug => ({ slug }))), [slugs[1], slugs[0]])
})

test('Open Loops preserves active sections, including fenced Markdown', () => {
  const sections = loopSections('# Open Loops\r\n## How it works\r\nInfo\r\n## Doing\r\n- **Check**\n~~~\n## Example\n~~~\n## Decide\nItem\n## Waiting\nPending\n## Closed recently\nPast')
  assert.deepEqual(sections.map(s => s.title), ['Doing', 'Decide', 'Waiting'])
  assert.deepEqual(sections.map(s => s.firstLine), [5, 10, 12])
  assert.match(sections[0].body, /## Example/)
  assert.doesNotMatch(JSON.stringify(sections), /Info|Past/)
  assert.deepEqual(loopSections('- one')[0], {title: 'Open', body: '- one', firstLine: 1})
})
