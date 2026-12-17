// A portable Markdown link, independent of a user's session and vault path.
export type LinkTarget = {project: string; bead: string; title: string}
export type Entry = {line: number; title: string; section: string; linked: boolean}

export function entries(markdown: string, loops: boolean) {
  const rows: Entry[] = []
  let section = '', skip = false, fence = ''
  markdown.split(/\r?\n/).forEach((line, i) => {
    if (fence) {
      if (line.trimStart().startsWith(fence) && /^(`+|~+)\s*$/.test(line.trim())) fence = ''
      return
    }
    fence = line.match(/^ {0,3}(`{3,}|~{3,})/)?.[1] || ''
    if (fence) return
    const heading = line.match(/^##\s+(.+?)\s*$/)
    if (heading) {
      section = heading[1]
      skip = loops && /^(how it works|closed\b|completed\b|done\b|archive\b)/i.test(section)
      return
    }
    const bullet = line.match(/^ {0,3}(?:[-+*]|\d+[.)])\s+(.+)/)
    if (!bullet || skip || /^\[[^ \]]\]\s/.test(bullet[1])) return
    const body = bullet[1].replace(/^\[ \]\s+/, '')
    const title = (body.match(/^\*\*([^*]+)\*\*/)?.[1] || body)
      .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1').replace(/[\[\]*_`]/g,'').trim()
    if (title) rows.push({line:i, title, section,
      linked:/\]\([^)]*\/kanban\/_strand\?[^)]*\bbead=|\[\[(?:strand\/|amythest:card:)|\/kanban\/[^ ]*#card-/.test(body)})
  })
  return rows
}

export function beadURL(base: string, {project, bead}: LinkTarget) {
  if (!/^\/(?!\/)/.test(base) || /[?#\\\s]/.test(base) || !project || !bead) throw new Error('Invalid bead link')
  const path = base.endsWith('/') ? base : base + '/'
  return path + 'kanban/_strand?' + new URLSearchParams({project,view:'board',bead})
}

export function attach(markdown: string, line: number, base: string, target: LinkTarget) {
  const href = beadURL(base, target)
  const title = (target.title || target.bead).replace(/[\x00-\x1f\x7f\[\]\\<>`*_]/g, ' ').replace(/\s+/g,' ').trim() || 'Open bead'
  const link = '[' + title + '](' + href + ')'
  const newline = markdown.includes('\r\n') ? '\r\n' : '\n'
  // Preserve mixed line endings, hard breaks and trailing Obsidian block IDs.
  const lines = markdown.split(/(?<=\n)/)
  if (line === -1) {
    if (markdown.includes('](' + href + ')')) return markdown
    return markdown + (markdown && !markdown.endsWith('\n') ? newline : '') + '- ' + link + newline
  }
  const current = lines[line]
  if (!current) throw new Error('The note changed. Refresh to link again.')
  if (current.includes('](' + href + ')')) return markdown
  const suffix = current.match(/(?:[ \t]+\^[\w-]+)?[ \t]*(?:\r?\n)?$/)?.[0] || ''
  lines[line] = current.slice(0, current.length - suffix.length) + ' · ' + link + suffix
  return lines.join('')
}
