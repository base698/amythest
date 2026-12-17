import * as esbuild from "esbuild"
import { sassPlugin } from "esbuild-sass-plugin"
import { cp, readdir, rm } from "node:fs/promises"

const watch = process.argv.includes("--watch")

// Excalidraw dynamically imports ~60 locale bundles, but Amythest's canvas UI
// is English-only (<html lang="en"> with no language switcher). Stubbing the
// non-English locale files keeps ~1.5 MB out of web/dist and the Go binary.
const stripUnusedExcalidrawLocales = {
  name: "strip-unused-excalidraw-locales",
  setup(build) {
    build.onLoad({ filter: /@excalidraw\/excalidraw\/dist\/prod\/locales\/.+\.js$/ }, (args) => {
      const file = args.path.split("/").pop() || ""
      if (file.startsWith("en-") || file === "en.js") return null
      return { contents: "export default {};", loader: "js" }
    })
  },
}

// Notes site + Canvas editor share one esbuild context and outdir so heavy
// dependencies like Mermaid (used by both Notes and mermaid-to-excalidraw)
// are bundled once instead of duplicated across web/dist.
const siteAndCanvas = await esbuild.context({
  entryPoints: {
    "src/main": "web/src/main.ts",
    "styles/main": "web/styles/main.scss",
    "canvas-ui/main": "web/canvas-ui/main.tsx",
  },
  bundle: true,
  minify: !watch,
  sourcemap: watch,
  format: "esm",
  splitting: true,
  target: "es2022",
  outdir: "web/dist",
  logLevel: "info",
  jsx: "automatic",
  conditions: [watch ? "development" : "production"],
  define: {
    "process.env.NODE_ENV": watch ? '"development"' : '"production"',
    "process.env.IS_PREACT": '"false"',
  },
  loader: { ".woff2": "file", ".ttf": "file", ".png": "file", ".svg": "file" },
  plugins: [sassPlugin(), stripUnusedExcalidrawLocales],
})

// Kanban / Strand React SPA, served under /kanban/ and /strand/.
const kanban = await esbuild.context({
  entryPoints: ["web/kanban-ui/main.tsx"],
  bundle: true,
  minify: !watch,
  sourcemap: watch,
  format: "esm",
  splitting: true,
  target: "es2022",
  outdir: "web/dist/kanban-ui",
  logLevel: "info",
  jsx: "automatic",
  conditions: [watch ? "development" : "production"],
  define: {
    "process.env.NODE_ENV": watch ? '"development"' : '"production"',
  },
})

// Excalidraw loads its hand-drawn fonts from EXCALIDRAW_ASSET_PATH. Ship them
// so nothing is fetched from a CDN; Xiaolai (12 MB of CJK glyphs) is left out
// and falls back to the system font.
async function copyCanvasFonts() {
  const src = "node_modules/@excalidraw/excalidraw/dist/prod/fonts"
  for (const family of await readdir(src)) {
    if (family === "Xiaolai") continue
    await cp(`${src}/${family}`, `web/dist/canvas-ui/fonts/${family}`, { recursive: true })
  }
}

async function copyStatic() {
  await cp("web/kanban-ui/index.html", "web/dist/kanban-ui/index.html")
  await copyCanvasFonts()
}

if (watch) {
  await siteAndCanvas.watch()
  await kanban.watch()
  await copyStatic()
} else {
  // Clean previous hashed chunks before emitting so stale files never linger
  // in web/dist or get embedded into the Go binary.
  await rm("web/dist", { recursive: true, force: true })
  await siteAndCanvas.rebuild()
  await kanban.rebuild()
  await copyStatic()
  await siteAndCanvas.dispose()
  await kanban.dispose()
}
