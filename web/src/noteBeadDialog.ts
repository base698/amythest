import { childLevels, restrictedParent } from '../../herdr/mods/strand/levels.js'
import {attach, beadURL, entries, type LinkTarget} from './noteBeads.ts'
import {pickBead} from './pickBead.ts'

function element<T extends keyof HTMLElementTagNameMap>(name: T, text?: string) {
  const el = document.createElement(name)
  if (text) el.textContent = text
  return el
}

type RawNote = {slug: string; version: string; markdown: string; title: string}
type Project = {project: string; nodes: {id: string; title: string; card?: {board:string; id:string}}[]}

export async function linkNote(base: string, slug: string, section?: string): Promise<boolean> {
  if (!slug || !/^\/(?!\/)/.test(base) || /[?#\\\s]/.test(base)) return false
  if (!base.endsWith('/')) base += '/'
  const dialog = element('dialog')
  dialog.className = 'note-bead-dialog'
  dialog.setAttribute('aria-label','Link bead')
  const header = element('header')
  const close = element('button','Close')
  close.type = 'button'
  const message = element('p','Reading note…')
  message.role = 'status'
  header.append(element('h2','Link bead'),close)
  dialog.append(header,message)
  document.body.append(dialog)
  const controller = new AbortController()
  let saving = false, saved = false
  dialog.oncancel = e => { if (saving) e.preventDefault() }
  close.onclick = () => { if (!saving) dialog.close() }
  const closed = new Promise<boolean>(resolve => {
    dialog.onclose = () => { controller.abort(); dialog.remove(); resolve(saved) }
  })
  dialog.showModal()
  const call = async (path: string, body?: unknown) => {
    const response = await fetch(base + path, { mode:'same-origin', credentials:'same-origin', cache:'no-store',
      redirect:'error', signal:controller.signal, ...(body ? {
        method:path === 'api/note' ? 'PUT' : 'POST', body: JSON.stringify(body),
        headers:{'Content-Type':'application/json','X-CSRF-Token':csrf}
      } : {}) })
    if (!response.ok) throw new Error('Request failed')
    return response.json()
  }
  let csrf = ''
  const readNote = async (): Promise<RawNote> => {
    const n = await call('api/note?' + new URLSearchParams({slug}))
    if (n.slug !== slug || !/^[a-f0-9]{64}$/.test(n.version) || typeof n.markdown !== 'string') throw new Error('Stale note')
    return n
  }
  const strand = 'kanban/api/strand'
  const boardChoices = () => call(strand+'?bindings=1') as Promise<Record<string,string>>
  try {
    const [note, session] = await Promise.all([readNote(),call('kanban/api/session')])
    csrf = session.csrf
    if (!csrf || !dialog.open) throw new Error('No session')
    const loops = slug === 'Tasks/Open-Loops'
    const rows = entries(note.markdown,loops)
    const unlinked = rows.filter(r => !r.linked && (!section || r.section === section))
    message.textContent = loops ? unlinked.length + ' without a bead' + (section ? ' in ' + section : '') : note.title
    const where = element('select')
    if (loops && !rows.length) {
      message.textContent = 'Add an open item to this note first, then link it to a bead.'
      return closed
    }
    for (const row of [...unlinked, ...rows.filter(r => !unlinked.includes(r))]) {
      const label = [row.section,row.title].filter(Boolean).join(' · ')
      where.add(new Option((row.linked ? 'Linked · ' : '') + label, String(row.line)))
    }
    // An Open Loops note may end in a closed or archived section.
    if (!loops) {
      where.add(new Option('Append to the note', '-1'))
      where.value = '-1'
    }
    const line = element('label','Where to put the link')
    line.append(where)
    const preview = element('p')
    preview.className = 'note-bead-preview'
    const existing = element('button','Choose existing bead')
    const create = element('button',session.areas ? 'New bead' : 'New backlog bead')
    const actions = element('div')
    actions.append(existing,create)
    const editor = element('div')
    const result = element('p')
    result.role = 'status'
    dialog.append(line,preview,actions,editor,result)
    const row = () => rows.find(r => r.line === Number(where.value))
    function reset() {
      preview.textContent = row()?.title || ''
      editor.replaceChildren()
      result.textContent = ''
    }
    where.onchange = reset
    reset()
    const commit = async (selected?: LinkTarget, input?: {project:string; board:string; title:string}) => {
      if (saving || !dialog.open) return
      saving = true
      const at = Number(where.value)
      for (const field of dialog.querySelectorAll('button,select,input')) field.setAttribute('disabled','')
      result.textContent = 'Checking note…'
      let wroteCard = false, writing = false
      try {
        if ((await readNote()).version !== note.version) throw new Error('Stale note')
        const project = selected?.project || input!.project
        if (input) {
          if ((await boardChoices())[project] !== input.board) throw new Error('The board moved')
          writing = true
          const created = await call('kanban/api/boards/'+encodeURIComponent(input.board)+'/cards',
            {title:input.title, status:'backlog', labels:[]})
          wroteCard = true
          if (!created.id || created.status !== 'backlog') throw new Error('Could not read created card')
          const view: Project = await call(strand+'?'+new URLSearchParams({project}))
          const matches = view.nodes.filter(n => n.card?.board === input.board && n.card.id === created.id)
          if (view.project !== project || matches.length !== 1) throw new Error('Cannot resolve new bead')
          selected = {project,bead:matches[0].id,title:matches[0].title}
        }
        if (!selected) throw new Error('No bead')
        const markdown = attach(note.markdown,at,base,selected)
        if (markdown !== note.markdown) {
          writing = true
          const response = await call('api/note',{slug,expectedVersion:note.version,markdown})
          if (!response.ok) throw new Error('Cannot save')
        }
        saved = true
        dialog.close()
      } catch {
        result.textContent = wroteCard ? 'Backlog bead created. Check the note, then choose the existing bead if the link is missing.' :
          writing ? 'Could not verify the save. Refresh the note and board before retrying.' :
            'The note or project changed or is unavailable. Close and reopen to check.'
        if (selected) {
          const link = element('a','Open bead')
          link.href = beadURL(base,selected)
          link.target = '_blank'
          link.rel = 'noopener noreferrer'
          result.append(' ',link)
        }
      } finally { saving = false; close.disabled = false }
    }
    if (session.areas) {
      type Item = {id:string; parent?:string; level:string; status:string; title:string}
      const choose = async (making:boolean) => {
        reset()
        try {
          const {revision,nodes} = await call(strand+'/areas?compact=1') as {revision:string; nodes:Item[]}
          const items = new Map(nodes.map(n => [n.id,n]))
          const where = element('select'), level = element('select'), title = element('input')
          const confirm = element('button',making?'Create and link':'Save link')
          where.setAttribute('aria-label',making?'Parent':'Bead')
          level.setAttribute('aria-label','Level')
          title.placeholder='Title'
          title.value=(row()?.title || '').slice(0,150)
          where.add(new Option(making?'New area':'Choose bead…',''))
          const path = (n:Item) => {
            const names=[n.title]
            while(n.parent && items.get(n.parent) && names.length<5){n=items.get(n.parent)!; names.unshift(n.title)}
            return names
          }
          for (const n of nodes) {
            if (n.status==='discarded' || (making && (n.level==='task' || restrictedParent(items,n.id)))) continue
            where.add(new Option(path(n).join(' / '),n.id))
          }
          where.onchange=()=>{
            level.replaceChildren()
            for(const l of childLevels(items.get(where.value)?.level || 'root')) level.add(new Option(l,l))
          }
          where.dispatchEvent(new Event('change'))
          editor.append(where)
          if(making) editor.append(level,title)
          editor.append(confirm)
          confirm.onclick=async()=>{
            let chosen=items.get(where.value)
            if(making){
              if(!title.value.trim() || !level.value || confirm.disabled) return
              confirm.disabled=true
              try {
                if((await readNote()).version!==note.version) throw new Error()
                const next=await call(strand+'/areas',{action:'new',revision,level:level.value,parent:where.value,title:title.value.trim(),status:level.value==='task'?'backlog':'ready'})
                chosen=next.nodes.find((b:Item)=>b.id===next.changed)
              } catch {result.textContent='Check the note and area before retrying.';return}
            }
            if(chosen) await commit({project:'Area · '+path(chosen)[0],bead:chosen.id,title:chosen.title})
          }
        } catch {result.textContent='Could not read areas.'}
      }
      existing.onclick=()=>void choose(false)
      create.onclick=()=>void choose(true)
      const legacy=element('button','Other projects')
      legacy.onclick=async()=>{const selected=await pickBead({base,signal:controller.signal}); if(selected) await commit(selected)}
      actions.append(legacy)
      return closed
    }
    existing.onclick = async () => {
      reset()
      const selected = await pickBead({base,signal:controller.signal})
      if (!selected || !dialog.open) return
      const confirm = element('button','Save link')
      confirm.onclick = () => void commit(selected)
      editor.append(element('strong',selected.project + ' · ' + selected.title),confirm)
    }
    create.onclick = async () => {
      reset()
      const board = element('select')
      const title = element('input')
      title.value = (row()?.title || '').slice(0,150)
      title.maxLength = 200
      const boardLabel = element('label','Board')
      boardLabel.append(board)
      const titleLabel = element('label','Bead title')
      titleLabel.append(title)
      const confirm = element('button','Create and link')
      confirm.disabled = true
      board.add(new Option('Choose a board…',''))
      board.onchange = title.oninput = () => { confirm.disabled = !title.value.trim() || !board.value }
      editor.append(boardLabel,titleLabel,confirm)
      try {
        const bindings = await boardChoices()
        for (const [project,id] of Object.entries(bindings)) {
          if (typeof id === 'string' && /^[a-z0-9][a-z0-9-]{0,63}$/.test(id)) board.add(new Option(project,project))
        }
        if (board.options.length === 1) throw new Error('No boards')
        confirm.onclick = () => void commit(undefined,{project:board.value,board:bindings[board.value],title:title.value.trim()})
      } catch { if (board.isConnected) result.textContent = 'No writable boards available. Choose an existing bead.' }
    }
  } catch { message.textContent = 'Could not read this note. Refresh and check your sign-in.' }
  return closed
}
