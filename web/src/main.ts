// Amythest client entrypoint. Feature islands re-run after SPA navigation.
import { setupDarkmode } from "./darkmode"
import { setupExplorer } from "./explorer"
import { setupSearch } from "./search"
import { setupGraph } from "./graph"
import { setupPopovers } from "./popover"
import { setupShare } from "./share"
import { setupTaskToggles, setupTaskTriage } from "./tasks"
import { setupBaseEditing } from "./bases"
import { setupStrandNotes } from "./strandNotes"
import { setupSPA } from "./spa"

function init() {
  setupDarkmode()
  setupExplorer()
  setupSearch()
  setupGraph()
  setupStrandNotes()
  setupPopovers()
  setupTaskToggles()
  setupTaskTriage()
  setupShare()
  setupBaseEditing()
  if (document.querySelector("pre.mermaid")) {
    void import("./mermaid").then((m) => m.renderMermaid())
  }
  if (document.querySelector(".model-embed")) {
    void import("./stl").then((m) => m.renderModels())
  }
}

init()
setupSPA(init)
