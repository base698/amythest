# Strand artifact manifests

A version 1 manifest pins a set of files and selects inputs for one handoff.
Copy the JSON and the named files, keeping the same layout under any bundle
directory. The manifest contains no file bytes. The Go package
`internal/strand/artifact` uses only the standard library.

## Example

This bundle has two UTF-8 files, each without a trailing newline.

| Bundle path | Entire file |
| --- | --- |
| `review/index.html` | `<link rel="stylesheet" href="css/review.css">` |
| `review/css/review.css` | `body{color:navy}` |

```json
{
  "version": 1,
  "graph": "demo",
  "bead": "review-1",
  "artifacts": [
    {
      "path": "review/index.html",
      "oid": "sha256:a27ab74c49f060fa352048cca4b7857ff45a07bd9f85abc5bb49b0cdd40d3c6e",
      "size": 45,
      "author": "ada",
      "assets": ["css/review.css"]
    },
    {
      "path": "review/css/review.css",
      "oid": "sha256:15734bd495cefba012235eb520cc4451ad43e2216d147948d1bec1cbff97d1a7",
      "size": 16,
      "author": "bo"
    }
  ],
  "inputs": ["review/index.html"],
  "stores": {
    "origin": "https://objects.example.invalid/strand",
    "archive": "s3://example-bucket/strand"
  }
}
```

## Format and selection

- `version` must be `1`. `artifacts` and `inputs` are required arrays.
  Optional `graph` and `bead` identify the handoff. Use UTF-8 JSON with
  unique field names. The manifest decoder rejects unknown fields.
- Each pointer requires a logical `path`, an `oid` consisting of `sha256:`
  followed by 64 lowercase hex digits, a nonnegative signed 64-bit byte
  `size` (including zero), and a nonblank `author` identifying the producer.
  Hash the exact bytes. Author is attribution supplied by the caller.
  A digest alone cannot authenticate an author or a manifest.
- Each bundle path occurs once. Two names may share one digest and must
  then agree on size. A file cannot also be a directory. Use literal,
  case-sensitive slash-separated relative paths for files, inputs and assets.
  Empty components, `.`, `..`, absolute paths, backslashes, colons and control
  characters are invalid. Choose names distinguishable on the destination
  filesystem. No URL decoding or environment expansion takes place.
- Every optional `assets` entry resolves from the declaring file's directory
  to another pointer. List each asset once per file. The package never
  crawls HTML, follows references in bytes or scans directories.
- `inputs` lists unique bundle paths in selection order. Each resolves to
  the pin in this manifest. `[]` selects nothing. `Manifest.Selected` returns
  those files first, then their assets in breadth-first discovery order,
  once per path. Shared assets retain one entry. Unlisted files stay out
  of the selection unless reached through an asset reference.
- Optional `stores` maps remote names to absolute object store base URLs
  with a host. Names must be distinct ignoring case. Omit credentials,
  query strings and fragments. A store can key bytes by `sha256/<hex>`
  across all names. Store choice does not affect a pin. The package performs
  no network operations and has no default remote or fallback.

## Local use

`artifact.Capture(dir, path, author)` streams a named file into a new pointer.
Declare assets explicitly and capture each as a separate pointer.
`json.Marshal` and `json.Unmarshal` validate a manifest. Use `m.Validate()`
for in-memory values. These checks require no filesystem access.

`m.Verify(dir)` also streams every named file, including unselected ones and
every name sharing a digest. It returns the first error. Missing files wrap
`fs.ErrNotExist`. A change in size or digest fails verification. Capture
changed bytes in a new manifest to select a new version.

Supply a stable local directory with trusted ancestors. The root itself and
all listed path components must be free of symbolic links. File reads use
`os.Root`, reject nonregular files and check file identity, length and
modification time around each read. Verification is a point-in-time check.
Keep the bundle stable through use.

## Workgraph compatibility

Call `artifact.ImportReference(record, path, author)` for one JSON record.
The caller chooses the portable name and keeps the enclosing workgraph
document, including any `recursive` flag and record order.

| Source | Identity read from the record |
| --- | --- |
| Vault index | Bare `sha256` and `stat[2]` from `[device, inode, size, mtime_ns, ctime_ns]` |
| Materialized input in `artifacts` | `target`, `oid` and `size` |
| Recording in `files` | `target`, `oid` and `size` |

An unpinned record fails import. Import never opens a target or refreshes
a missing digest from a mutable source. Verify the corresponding bundle
bytes separately. Retain the returned `Origin` locally for reverse conversion.
`origin.Export(pointer)` restores the original record metadata, including
`originalTarget`, `savedTarget`, `title`, `graphs` and `restored` when present.
It rejects changes to path, digest or size. Machine-local metadata stays
outside the portable JSON.

Run `go test ./internal/strand/artifact` for the synthetic fixtures.
