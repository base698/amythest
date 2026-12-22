// All three entry points use the same browser preferences. System mode is
// the absence of an override, including for existing Notes readers.
let refresh: (() => void) | undefined

export function paletteNames() {
  // Shipped alongside the matching CSS rules, including amythest.yaml palettes.
  const names = typeof document !== 'undefined' && getComputedStyle(document.documentElement).getPropertyValue('--amy-palettes').trim()
  return names ? names.split(/\s+/) : ['default', 'omarchy']
}

function stored(key: string) {
  try { return localStorage.getItem(key) } catch { return null }
}

// Re-sync controls after Notes morphs or a React command bar mounts. Bind
// once so changing screens never adds another listener.
export function setupDarkmode() {
  if (refresh) return refresh()
  const root = document.documentElement
  const systemDark = matchMedia('(prefers-color-scheme: dark)')
  let mode = stored('theme')
  let palette = stored('palette') || 'default'

  function sync() {
    const override = mode === 'dark' || mode === 'light' ? mode : null
    const theme = override ?? (systemDark.matches ? 'dark' : 'light')
    const picker = document.querySelector<HTMLSelectElement>('#theme-select')
    const appearance = document.querySelector<HTMLSelectElement>('#theme-mode')
    if (appearance) appearance.value = override ?? 'system'
    if (picker) {
      if (![...picker.options].some(o => o.value === palette)) palette = 'default'
      picker.value = palette
    }
    if (root.dataset.theme === theme && (root.dataset.palette || 'default') === palette) return
    root.dataset.theme = theme
    if (palette === 'default') delete root.dataset.palette
    else root.dataset.palette = palette
    document.dispatchEvent(new CustomEvent('themechange', { detail: { theme, palette } }))
  }

  refresh = sync
  sync()
  systemDark.addEventListener('change', sync)
  window.addEventListener('storage', event => {
    if (event.key !== null && event.key !== 'palette' && event.key !== 'theme') return
    mode = stored('theme')
    palette = stored('palette') || 'default'
    sync()
  })
  document.addEventListener('change', event => {
    const select = event.target
    if (!(select instanceof HTMLSelectElement)) return
    if (select.id === 'theme-mode') mode = select.value === 'system' ? null : select.value
    else if (select.id === 'theme-select') palette = select.value
    else return
    try {
      if (select.id === 'theme-select') localStorage.setItem('palette', palette)
      else if (mode) localStorage.setItem('theme', mode)
      else localStorage.removeItem('theme')
    } catch { /* Preferences still work on the current page without storage. */ }
    sync()
  })
}
