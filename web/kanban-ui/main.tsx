import { StrictMode } from 'react'
import { WorkProvider } from './Work'
import { createRoot } from 'react-dom/client'
import { App } from './App'
import { setupDarkmode } from '../src/darkmode'

setupDarkmode()

createRoot(document.getElementById('root')!).render(<StrictMode><WorkProvider><App /></WorkProvider></StrictMode>)
