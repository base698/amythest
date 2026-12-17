import { parseMarkdown, type Block, type Inline } from './markdown.ts'

function plain(content: Inline[]): string {
  return content.map(part => {
    if (part.kind === 'br') return ' '
    return 'text' in part ? part.text : plain(part.children)
  }).join('').trim()
}

// Use the same Markdown structure as the opened card so task counts, nesting,
// and examples in code fences all agree with the live checkboxes.
export function cardSummary(description: string) {
  let completed = 0, total = 0, next = '', summary = ''
  function visit(blocks: Block[]) {
    for (const block of blocks) {
      if (block.kind === 'list') {
        for (const item of block.items) {
          if (item.task) {
            total++
            if (item.task.checked) completed++
            else if (!next) next = plain(item.content)
          } else if (!summary) summary = plain(item.content)
          visit(item.children)
        }
      } else if (block.kind === 'quote') visit(block.children)
      else if (block.kind === 'paragraph' && !summary) summary = plain(block.content)
    }
  }
  visit(parseMarkdown(description))
  return { completed, total, next, summary }
}
