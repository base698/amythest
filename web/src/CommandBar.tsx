import { useEffect, type ReactNode } from 'react'
import '../styles/commandBar.css'

type Props = {
  base: string
  active: 'Now' | 'Browse' | 'Focus' | 'Canvas' | 'Strand'
  search: ReactNode
  access?: boolean
  logout?: () => void
  onFocus?: () => void
  changeTab?: (browse: boolean) => void
}

// Keep ordinary cross-app links so opening another view in a new tab and
// returning to an editor both work. Notes renders this bar in base.html.
export function CommandBar({ base, active, search, access, logout, onFocus, changeTab }: Props) {
  const home = base
  useEffect(() => {
    const previous = document.title
    document.title = active + ' — Amythest'
    return () => { document.title = previous }
  }, [active])
  return <header className="amy-nav"><div className="amy-bar">
    <a className="amy-brand" href={home} aria-label="Amythest home">Amythest</a>
    <nav aria-label="Amythest">
      {['Now', 'Browse'].map((name, index) => changeTab
        ? <button key={name} type="button" aria-pressed={active === name} onClick={() => changeTab(!!index)}>{name}</button>
        : <a key={name} href={home + (index ? '?tab=browse' : '')}
            aria-current={index && active === 'Strand' ? 'location' : undefined}>{name}</a>)}
      <a href={home + 'strand/focus'} onClick={event => {
        if (!onFocus || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
        event.preventDefault()
        onFocus()
      }} aria-current={active === 'Focus' ? 'page' : undefined}>Focus</a>
      <a href={base + 'notes'}>Notes</a>
      <a href={base + 'canvas/'} aria-current={active === 'Canvas' ? 'page' : undefined}>Canvas</a>
    </nav>
    {search}
    {(access || logout) && <>
      <button className="amy-settings" type="button" aria-label="Settings" popoverTarget="amy-menu"><span>Settings</span></button>
      <div id="amy-menu" popover="auto">
        {access && <a href={base + 'settings/access'}>Access</a>}
        {logout && <button type="button" onClick={logout}>Sign out</button>}
      </div>
    </>}
  </div></header>
}
