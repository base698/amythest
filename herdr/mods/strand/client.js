// Only the signed-in amy client selects the server and account. Send each
// value as a separate argument. Never ask for the picker's full draft.
const workspaceErrors = new Set([
  "Strand is local. Choose amythest in strand.viewer to read the workspace picker.",
  "The workspace picker is not enabled on this server.",
  "The workspace picker is not available to this sign-in or workspace.",
]);

export async function readAmy(exec, home, request) {
  const { op, project, bead, canvases, routes, space } = request;
  const picker = op === "workspace";
  const failure = picker ? "Cannot read the workspace picker. Check amy workspace strand and your connection."
    : "Cannot load Strand. Check amy strand and your connection.";
  const args = picker ? ["workspace", "strand", "-panel"] : ["strand"];
  if (picker) {
    if (space) {
      if (!space.machine || !space.id) throw new Error(failure);
      args.push("-machine", space.machine, "-space", space.id);
    }
  } else if (op === "viewer") {
    if (project) args.push("-project", project);
    else if (request.areas) args.push("-areas");
    if (canvases) {
      if (!project || !bead) throw new Error(failure);
      args.push("-bead", bead, "-canvases");
    } else if (routes) {
      if (!project) throw new Error(failure);
      args.push("-routes");
    }
  } else throw new Error(failure);

  // Use PATH only when the preferred binary cannot start. A rejected
  // account or malformed response must never switch the source.
  let result, binary = home + "/bin/amy";
  try {
    result = await exec(binary, args, {timeout:16000});
  } catch {
    try {
      binary = "amy";
      result = await exec(binary, args, {timeout:16000});
    } catch {
      // Not an answer from amy, so it can't turn off a saved remoteOnly.
      if (!picker && !project) return {viewer:"local", missing:true};
      throw new Error(failure);
    }
  }
  // Older clients reject this flag before reading a session. Retry only that
  // usage error, with the same binary and the original list command.
  if (args[1] === "-areas" && result.code !== 0 &&
      /^flag provided but not defined: -areas(?:\r?\n|$)/.test(result.stderr)) {
    result = await exec(binary, ["strand"], {timeout:16000});
  }
  if (result.code !== 0) {
    const message = result.stderr.trim();
    if (picker && workspaceErrors.has(message)) throw new Error(message);
    throw new Error(failure);
  }
  try {
    const data = JSON.parse(result.stdout);
    if (!data || typeof data !== "object" || Array.isArray(data)) throw new Error();
    if (picker && (!Array.isArray(data.spaces) || data.view ||
        (space && (data.space?.id !== space.id || data.space?.machine !== space.machine || !data.pairing))))
      throw new Error();
    return data;
  } catch {
    throw new Error(failure);
  }
}

// The mod's one search: the server amy is configured for (cli.yaml), remote
// or 127.0.0.1. Nothing is searched locally. The query is one argument after
// "--", so it is never read as a flag.
const searchFailure = "Search is unavailable. Check amy and your connection.";

export async function searchAmy(exec, home, q, limit = 30) {
  const args = ["search", "-json", "-limit", String(limit), "--", q];
  let result;
  try {
    result = await exec(home + "/bin/amy", args, {timeout:16000});
  } catch {
    try {
      result = await exec("amy", args, {timeout:16000});
    } catch {
      throw new Error(searchFailure);
    }
  }
  if (result.code !== 0) throw new Error(searchFailure);
  let data;
  try {
    data = JSON.parse(result.stdout);
  } catch {
    throw new Error(searchFailure);
  }
  const endpoint = data?.endpoint;
  if (typeof endpoint !== "string" || !/^https?:\/\/[^\s]+$/.test(endpoint) || !Array.isArray(data.hits)) throw new Error(searchFailure);
  // Only links under the configured server are kept, so a result can never
  // send the browser anywhere else.
  const hits = data.hits.filter(h => h && typeof h.title === "string" && typeof h.kind === "string" &&
    typeof h.href === "string" && h.href.startsWith(endpoint + "/") && !/[\s\\]/.test(h.href));
  return { endpoint, hits };
}

// Server Work results that name a file in this graph light up that artifact,
// the way the old local content search did.
export function artifactHits(hits, artifacts, q) {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean);
  const out = new Map();
  for (const h of hits) {
    const p = h.kind === "work" ? h.path || "" : h.kind === "file" ? h.path || "" : "";
    if (!p) continue;
    const name = p.split("/").pop();
    for (const a of artifacts) {
      if (out.has(a.target)) continue;
      if (a.target === p || a.target.endsWith("/" + p) || (name && a.target.split("/").pop() === name)) {
        out.set(a.target, { target: a.target, words, snippet: h.text || "" });
      }
    }
  }
  return out;
}
