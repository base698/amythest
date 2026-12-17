import { parseMarkdown, type Block, type Inline } from './markdown.ts'

// Links to issues in other trackers. They live in the description as plain
// Markdown, so they follow the normal draft, save and conflict checks. They
// never touch external_ref, which identifies migrated cards. Recognition only
// reads the address: nothing here makes a request.
export type ExternalIssue = {
  id: string // the same issue has the same id, however its address was copied
  label: string
  host: string
  url: string
}
export type ParsedIssue = { issue: ExternalIssue } | { problem: string }

const NUMBER = /^[1-9]\d{0,9}$/
const JIRA_KEY = /^[a-z][a-z0-9_]{0,31}-[1-9]\d{0,9}$/i
const UNKNOWN = { problem: 'Use the address of one GitHub issue, Azure DevOps work item or Jira issue.' }

// Names come from the pasted address. Use one only if it stays plain text in
// any Markdown renderer.
function plainLabel(label: string, fallback: string) {
  return label.length > 120 || /[\p{C}[\]\\`*<>&~|!]|__|(?<![\p{L}\p{N}])_|_(?![\p{L}\p{N}])/u.test(label) ? fallback : label
}

type Found = { id: string; label: string; path: string }

function azure(host: string, parts: string[], query: URLSearchParams): Found | undefined {
  const at = parts.findIndex(p => /^_(workitems|boards|backlogs|sprints|queries)$/i.test(p))
  if (at < 0) return
  const item = parts[at].toLowerCase() === '_workitems'
  const number = item && parts[at + 1]?.toLowerCase() === 'edit' && parts.length === at + 3 ? parts[at + 2]
    : item && parts.length === at + 1 ? query.get('id') || query.get('workitem') : query.get('workitem')
  if (!number || !NUMBER.test(number)) return
  let scope = parts.slice(0, at)
  const org = /^([a-z0-9-]+)\.visualstudio\.com$/.exec(host)?.[1]
  const cloud = host === 'dev.azure.com'
  if (cloud) scope = scope.slice(0, 2) // organization and project, without a team
  if ((!org && !scope.length) || scope.length > 5) return
  const names = scope.map(p => decodeURIComponent(p))
  if (names.some(n => /[\p{Cc}/\\]/u.test(n))) return
  const project = org ? names.filter(n => n.toLowerCase() !== 'defaultcollection')[0] : names.length > 1 ? names.at(-1) : undefined
  // Work item numbers are unique in a cloud organization, under either of its
  // addresses. A server's address doesn't say which part is the collection.
  const owner = org || cloud ? 'dev.azure.com/' + (org || names[0]) : [host, ...names].join('/')
  return {
    id: `azure:${owner.toLowerCase()}#${number}`,
    label: plainLabel(`Azure DevOps ${project ? project + ' ' : ''}#${number}`, `Azure DevOps #${number}`),
    path: ['', ...scope, '_workitems', 'edit', number].join('/'),
  }
}

function github(host: string, parts: string[]): Found | undefined {
  const [owner, repo, kind, number] = parts
  if (parts.length !== 4 || kind !== 'issues' || !NUMBER.test(number) ||
    ![owner, repo].every(p => /^[\w.-]{1,100}$/.test(p))) return
  return {
    id: `github:${host.replace(/^www\.(?=github\.com$)/, '')}/${owner}/${repo}#${number}`.toLowerCase(),
    label: plainLabel(`GitHub ${owner}/${repo}#${number}`, `GitHub issue #${number}`),
    path: '/' + parts.join('/'),
  }
}

function jira(host: string, parts: string[], query: URLSearchParams): Found | undefined {
  // Jira can live below a path such as /jira. Cloud also uses /jira/software
  // and similar for its own pages, and those are not part of the base.
  let at = parts.findIndex((p, i) => p === 'browse' ||
    (p === 'jira' && /^(software|core|servicedesk)$/.test(parts[i + 1] || '')))
  if (at < 0) at = parts.findIndex(p => /^(projects|secure|issues)$/.test(p))
  if (at < 0 || at > 3 || !parts.slice(0, at).every(p => /^[\w.-]+$/.test(p))) return
  if (parts[at] === 'browse' && parts.length !== at + 2) return
  const last = parts.at(-1)!
  const key = (JIRA_KEY.test(last) ? last : query.get('selectedIssue') || '').toUpperCase()
  if (!JIRA_KEY.test(key)) return
  const path = ['', ...parts.slice(0, at), 'browse', key].join('/')
  return { id: `jira:${host}${path.toLowerCase()}`, label: plainLabel('Jira ' + key, 'Jira issue'), path }
}

// Hosts are never matched to a list, so a company's own domain works. The
// result is rebuilt from the parts that name the issue. Queries and fragments
// can carry tokens, filters or comment positions and are always dropped.
export function parseIssue(input: string): ParsedIssue {
  const text = input.trim()
  if (!text) return { problem: 'Paste the address of an issue.' }
  if (text.length > 2048 || /[\s\p{C}\\<>"]/u.test(text) || !/^https?:\/\/[^/]/i.test(text)) {
    return { problem: 'Enter one full web address that starts with https://.' }
  }
  try {
    const url = new URL(text)
    if (url.username || url.password) return { problem: 'Remove the user name or password from the address.' }
    if (url.protocol !== 'https:') return { problem: 'Use the https:// address of this issue.' }
    const parts = url.pathname.split('/').filter(Boolean)
    const found = azure(url.host, parts, url.searchParams) || github(url.host, parts) || jira(url.host, parts, url.searchParams)
    if (!found) return UNKNOWN
    // A URL leaves these as they are, but they can end a Markdown link early.
    const path = found.path.replace(/[()[\]|*]/g, c => '%' + c.charCodeAt(0).toString(16).toUpperCase())
    return { issue: { id: found.id, label: found.label, host: url.host, url: 'https://' + url.host + path } }
  } catch {
    return { problem: 'Enter one full web address that starts with https://.' }
  }
}

// Read the same structure the card shows, so an address in a code example is
// not a link here either.
export function issuesIn(description: string): ExternalIssue[] {
  const found = new Map<string, ExternalIssue>()
  function inline(content: Inline[]) {
    for (const part of content) {
      if (part.kind === 'link') {
        const parsed = parseIssue(part.href.replace(/[.,;:!?'"*]+$/, ''))
        if ('issue' in parsed && !found.has(parsed.issue.id)) found.set(parsed.issue.id, parsed.issue)
      } else if ('children' in part) inline(part.children)
    }
  }
  function visit(blocks: Block[]) {
    for (const block of blocks) {
      if (block.kind === 'list') for (const item of block.items) { inline(item.content); visit(item.children) }
      else if (block.kind === 'quote') visit(block.children)
      else if ('content' in block) inline(block.content)
    }
  }
  visit(parseMarkdown(description))
  return [...found.values()]
}

// Appends one ordinary paragraph and leaves every existing character alone.
// Line numbers stay the same too, so checklist clicks still hit their task.
export function addIssue(description: string, input: string, limit = Infinity):
  { description: string; issue: ExternalIssue } | { problem: string } {
  const parsed = parseIssue(input)
  if ('problem' in parsed) return parsed
  const { issue } = parsed
  if (issuesIn(description).some(i => i.id === issue.id)) return { problem: issue.label + ' is already linked.' }
  const newline = description.includes('\r\n') ? '\r\n' : '\n'
  const gap = !description.trim() || /\n\r?\n$/.test(description) ? '' : description.endsWith('\n') ? newline : newline + newline
  const next = `${description.trim() ? description : ''}${gap}External issue: [${issue.label}](${issue.url})`
  if (new TextEncoder().encode(next).length > limit) return { problem: 'The description is too long for another link.' }
  if (!issuesIn(next).some(i => i.id === issue.id)) return { problem: 'Close the code block at the end of the description first.' }
  return { description: next, issue }
}

// Only a line written by addIssue can be removed with a click. A link that
// someone put in a sentence or a list belongs to their text.
export function removeIssue(description: string, id: string): string | undefined {
  const lines = description.split('\n')
  for (let i = 0; i < lines.length; i++) {
    const url = /^External issue: \[[^\]]+\]\((\S+)\)\s*$/.exec(lines[i])?.[1]
    const parsed = url && parseIssue(url)
    if (!parsed || !('issue' in parsed) || parsed.issue.id !== id) continue
    const before = i > 0 && !lines[i - 1].trim()
    const after = i === 0 && lines.length > 1 && !lines[1].trim()
    const rest = lines.filter((_, n) => n !== i && !(before && n === i - 1) && !(after && n === 1))
    let next = rest.join('\n')
    if (i === lines.length - 1 && next.endsWith('\r')) next = next.slice(0, -1)
    // The same line inside a code block is an example. Leave it.
    if (!issuesIn(next).some(issue => issue.id === id)) return next
  }
}

// Text for a report elsewhere. It holds no address of this board.
export function issueSummary(title: string, status: string, issues: ExternalIssue[]) {
  return [`${title.replace(/\s+/g, ' ').trim()} (${status})`, ...issues.map(i => `- ${i.label}: ${i.url}`)].join('\n')
}
