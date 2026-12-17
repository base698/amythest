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
    if (canvases) {
      if (!project || !bead) throw new Error(failure);
      args.push("-bead", bead, "-canvases");
    } else if (routes) {
      if (!project) throw new Error(failure);
      args.push("-routes");
    }
  } else throw new Error(failure);

  // Match the previous bridge's binary preference. A nonzero exit or a
  // malformed response is final, including when the account lost access.
  let result;
  try {
    result = await exec(home + "/bin/amy", args, {timeout:16000});
  } catch {
    try {
      result = await exec("amy", args, {timeout:16000});
    } catch {
      // Not an answer from amy, so it can't turn off a saved remoteOnly.
      if (!picker && !project) return {viewer:"local", missing:true};
      throw new Error(failure);
    }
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
