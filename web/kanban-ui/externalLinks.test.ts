import assert from 'node:assert/strict'
import test from 'node:test'
import { cardDraft, cardPatch, saveCardPatch } from './cardEdits.ts'
import { addIssue, issuesIn, issueSummary, parseIssue, removeIssue } from './externalLinks.ts'
import { toggleTaskLine } from './markdown.ts'
import { planStrandEdit } from './strandEdits.ts'

function issue(input: string) {
  const result = parseIssue(input)
  assert.ok('issue' in result, `${input}: ${JSON.stringify(result)}`)
  return result.issue
}
function problem(result: object) {
  assert.ok('problem' in result, JSON.stringify(result))
  return String(result.problem)
}
function added(text: string, url: string) {
  const result = addIssue(text, url)
  assert.ok('description' in result, JSON.stringify(result))
  return result.description
}
const hub = 'https://github.com/acme/app/issues/12'
const line = `External issue: [GitHub acme/app#12](${hub})`

test('recognizes each tracker on public and company domains', () => {
  const cases: [string, string, string][] = [
    [hub, 'GitHub acme/app#12', hub],
    ['https://git.corp.example:8443/Team/my_app/issues/7/', 'GitHub Team/my_app#7', 'https://git.corp.example:8443/Team/my_app/issues/7'],
    ['https://dev.azure.com/acme/Web%20Shop/_workitems/edit/42', 'Azure DevOps Web Shop #42', 'https://dev.azure.com/acme/Web%20Shop/_workitems/edit/42'],
    ['https://dev.azure.com/acme/Shop/_boards/board/t/Team%20A/Stories?workitem=42', 'Azure DevOps Shop #42', 'https://dev.azure.com/acme/Shop/_workitems/edit/42'],
    ['https://dev.azure.com/acme/_workitems/edit/42', 'Azure DevOps #42', 'https://dev.azure.com/acme/_workitems/edit/42'],
    ['https://acme.visualstudio.com/DefaultCollection/Shop/_workitems?id=42&_a=edit', 'Azure DevOps Shop #42', 'https://acme.visualstudio.com/DefaultCollection/Shop/_workitems/edit/42'],
    ['https://tfs.corp.example/tfs/Main/Shop/_workitems/edit/42', 'Azure DevOps Shop #42', 'https://tfs.corp.example/tfs/Main/Shop/_workitems/edit/42'],
    ['https://acme.atlassian.net/browse/ops-9', 'Jira OPS-9', 'https://acme.atlassian.net/browse/OPS-9'],
    ['https://acme.atlassian.net/jira/software/c/projects/OPS/boards/3?selectedIssue=OPS-9', 'Jira OPS-9', 'https://acme.atlassian.net/browse/OPS-9'],
    ['https://work.corp.example/jira/browse/OPS-9', 'Jira OPS-9', 'https://work.corp.example/jira/browse/OPS-9'],
    ['https://work.corp.example/jira/projects/OPS/issues/OPS-9?filter=mine', 'Jira OPS-9', 'https://work.corp.example/jira/browse/OPS-9'],
    ['https://jira.corp.example/secure/RapidBoard.jspa?rapidView=1&selectedIssue=OPS-9', 'Jira OPS-9', 'https://jira.corp.example/browse/OPS-9'],
  ]
  for (const [input, label, url] of cases) {
    const found = issue(` ${input}\n`)
    assert.deepEqual([found.label, found.url, found.host], [label, url, new URL(url).host], input)
    assert.equal(issue(url).id, found.id, 'The stored address is the same issue: ' + input)
  }
})

test('refuses unsafe, ambiguous and unrelated addresses', () => {
  for (const input of ['', 'javascript:alert(1)', 'data:text/html,x', '//github.com/acme/app/issues/1', 'github.com/acme/app/issues/1', 'ABC-1',
    'http://jira.corp.example/browse/OPS-9', 'https://user:secret@github.com/acme/app/issues/1', 'https://token@github.com/acme/app/issues/1',
    hub + ' ' + hub, 'https://github.com/acme/app\n/issues/1', 'https://github.com\\@evil.example/acme/app/issues/1', 'https://git\u202ehub.com/a/b/issues/1',
    'https://github.com/acme/app', 'https://github.com/acme/app/issues', 'https://github.com/acme/app/issues/0', 'https://github.com/acme/app/pull/3',
    'https://github.com/acme/app/issues/12x', 'https://gitlab.com/acme/app/-/issues/4', 'https://dev.azure.com/acme/Shop/_workitems',
    'https://dev.azure.com/acme/Shop/_git/app/pullrequest/4', 'https://dev.azure.com/acme/%ZZ/_workitems/edit/4', 'https://dev.azure.com/acme/a%2Fb/_workitems/edit/4',
    'https://jira.corp.example/browse/OPS', 'https://jira.corp.example/browse/OPS-9/extra', 'https://example.com/?selectedIssue=OPS-9',
    'https://github.com/acme/app/issues/1?' + 'x'.repeat(2048)]) problem(parseIssue(input))
  assert.match(problem(parseIssue('https://user:secret@github.com/acme/app/issues/1')), /password/)
  assert.doesNotMatch(problem(parseIssue('https://user:secret@github.com/acme/app/issues/1')), /secret/)
  assert.match(issue('https://gіthub.com/acme/app/issues/1').host, /^xn--/, 'A lookalike host shows its real name')
})

test('drops queries and fragments, which can hold private details', () => {
  const found = issue(hub + '?token=hunter2&q=private#issuecomment-5')
  assert.equal(found.url, hub)
  assert.doesNotMatch(added('', hub + '?token=hunter2#x'), /hunter2/)
})

test('names from an address cannot change the Markdown around them', () => {
  for (const name of ['a%5D(evil.example)%5B', '%60code%60', '*Shop*', '_Shop_', '%3Cb%3E', 'x%E2%80%AEy']) {
    const url = `https://tfs.corp.example/tfs/${name}/_workitems/edit/4`
    const text = added('Intro', url)
    assert.match(text, /\[Azure DevOps #4\]\(https:\/\/tfs\.corp\.example\/[^\s()[\]]+\)$/, text)
    assert.deepEqual(issuesIn(text).map(i => i.host), ['tfs.corp.example'])
  }
  const parens = added('', 'https://dev.azure.com/acme/Shop%20(old)/_workitems/edit/4')
  assert.equal(parens, 'External issue: [Azure DevOps Shop (old) #4](https://dev.azure.com/acme/Shop%20%28old%29/_workitems/edit/4)')
  assert.equal(issuesIn(parens).length, 1)
})

test('one issue is linked once, whichever address was copied', () => {
  const same: [string, string][] = [
    [hub, 'https://www.github.com/ACME/App/issues/12#issuecomment-1'],
    ['https://dev.azure.com/acme/Shop/_workitems/edit/42', 'https://acme.visualstudio.com/_workitems/edit/42'],
    ['https://acme.atlassian.net/browse/OPS-9', 'https://acme.atlassian.net/jira/core/projects/OPS/board?selectedIssue=ops-9'],
  ]
  for (const [a, b] of same) {
    const text = added('Intro', a)
    assert.match(problem(addIssue(text, b)), /already linked/)
    assert.equal(issuesIn(`${text}\n\nSee ${b}.`).length, 1)
  }
  const other = added(added('', hub), 'https://git.corp.example/acme/app/issues/12')
  assert.equal(issuesIn(other).length, 2, 'The same number on another host is another issue')
})

test('finds links in prose, lists and quotes but not in code', () => {
  const jira = 'https://jira.corp.example/browse/OPS-'
  const text = `See ${jira}1, or **[this](${jira}2)**.\n\n- [ ] Fix ${jira}3\n  - ${jira}4\n\n> ${jira}5\n\n\`${jira}6\`\n\n\`\`\`\n${jira}7\n\`\`\``
  assert.deepEqual(issuesIn(text).map(i => i.label), [1, 2, 3, 4, 5].map(n => 'Jira OPS-' + n))
})

test('adding and removing keep the rest of the description exactly', () => {
  for (const text of ['', 'Intro', 'Intro  \n- [ ] Task', 'One\r\n\r\nTwo', '```\ncode\n```']) {
    const next = added(text, hub)
    assert.ok(next.startsWith(text) && next.endsWith(line))
    assert.equal(removeIssue(next, issue(hub).id), text)
  }
  assert.equal(added('Intro\n', hub), 'Intro\n\n' + line)
  assert.equal(added('Intro\n\n', hub), 'Intro\n\n' + line)
  const middle = added('Intro', hub) + '\n\nAfter'
  assert.equal(removeIssue(middle, issue(hub).id), 'Intro\n\nAfter')
  assert.equal(removeIssue(line + '\n\nAfter', issue(hub).id), 'After')
  assert.equal(removeIssue(`See [the issue](${hub}).`, issue(hub).id), undefined, 'Prose is not ours to remove')
  assert.equal(removeIssue('```\n' + line + '\n```\n\n' + line, issue(hub).id), '```\n' + line + '\n```', 'The example stays')
  const tasks = added('- [ ] One\n- [ ] Two', hub)
  assert.equal(toggleTaskLine(tasks, 1, true, '2026-01-02').split('\n')[1], '- [x] Two ✅ 2026-01-02')
})

test('refuses a link that would not show or fit', () => {
  assert.match(problem(addIssue('```\nopen', hub)), /code block/)
  assert.ok('description' in addIssue('x'.repeat(10000 - line.length - 2), hub, 10000))
  assert.match(problem(addIssue('x'.repeat(10000 - line.length - 1), hub, 10000)), /too long/)
  assert.match(problem(addIssue('é'.repeat(4980), hub, 10000)), /too long/, 'The server counts bytes')
})

test('a board card saves only its description, guarded by the version that was read', async () => {
  const card = { id: 'c1', title: 'Card', description: 'Intro', priority: 'p2', status: 'ready', labels: [], createdAt: '', updatedAt: '', external_ref: 'legacy:c1' } as const
  const base = cardDraft({ ...card, labels: [] })
  const patch = cardPatch(base, { ...base, description: added(base.description, hub) })
  assert.deepEqual(patch, { description: 'Intro\n\n' + line, expectedDescription: 'Intro' })
  let writes = 0
  const result = await saveCardPatch(patch, async () => { writes++; throw Object.assign(new Error('changed'), { status: 409 }) },
    async () => ({ ...card, labels: [], description: 'Someone else’s text' }))
  assert.equal(result.conflict, true)
  assert.equal(writes, 1, 'A conflict is never retried')
})

test('a bead saves only its description, and a changed project or read-only snapshot refuses it', () => {
  const node = { id: 'wg-a', title: 'Bead', type: 'task', status: 'open', column: 'ready', priority: 2, description: 'Intro', external_ref: 'legacy:a' } as const
  const base = { project: 'desk', project_id: 'pid', revision: 'rev1', canEdit: true, nodes: [node] }
  const input = { base, current: base, bead: 'wg-a', csrf: 'token', draft: { description: added('Intro', hub) } }
  const plan = planStrandEdit(input)
  assert.ok('patch' in plan)
  assert.deepEqual(plan.patch, { project_id: 'pid', revision: 'rev1', bead: 'wg-a', description: 'Intro\n\n' + line })
  assert.match(problem(planStrandEdit({ ...input, current: { ...base, revision: 'rev2' } })), /changed/)
  assert.match(problem(planStrandEdit({ ...input, base: { ...base, canEdit: false } })), /read-only/)
})

test('a summary has the title, status and issue links only', () => {
  assert.equal(issueSummary('Ship\n it ', 'In progress', issuesIn(`Private note\n\n${line}`)), `Ship it (In progress)\n- GitHub acme/app#12: ${hub}`)
})
