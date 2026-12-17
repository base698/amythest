export const loopsSlug = 'Tasks/Open-Loops'

export function dailyNotes(notes: { slug: string }[]) {
  return [...new Set(notes.map(n => n.slug).filter(slug => /^Daily-Notes\/\d{4}-\d{2}-\d{2}$/.test(slug)))].sort().reverse()
}

// Open Loops is an ordinary note. Preserve its Markdown and the author's
// ordering, while keeping instructions and closed items out of active work.
export function loopSections(markdown: string) {
  const result: { title: string; body: string }[] = []
  let fence = ''
  let section: typeof result[number] | undefined
  for (const line of markdown.split(/\r?\n/)) {
    const marker = line.match(/^ {0,3}(`{3,}|~{3,})/)?.[1]
    if (marker && !fence) fence = marker
    else if (marker?.startsWith(fence)) fence = ''
    const heading = !fence && line.match(/^##\s+(.+?)\s*$/)
    if (heading) {
      section = undefined
      if (!/^(how it works|closed\b|completed\b|done\b|archive\b)/i.test(heading[1])) {
        section = { title: heading[1], body: '' }
        result.push(section)
      }
    } else if (section) section.body += line + '\n'
  }
  if (!result.length && !/^##\s/m.test(markdown)) return [{ title: 'Open', body: markdown }]
  return result.filter(group => group.body.trim())
}
