// The packages a file needs and the project does not have. The runtime says
// so in a lint warning that names the command (`official.InstallHint`): "…
// install the official package with `mhl extension install mhl.mcp`". The
// studio offers to run it with the bundled runtime.
import type { Diagnostic } from "./types";

const HINT = /`mhl extension install ([a-z][a-z0-9._-]*)`/;

/** The ids those warnings name, each once, in the order they appear. */
export function missingPackages(diagnostics: Pick<Diagnostic, "message">[]): string[] {
  const ids: string[] = [];
  for (const d of diagnostics) {
    const id = HINT.exec(d.message)?.[1];
    if (id && !ids.includes(id)) ids.push(id);
  }
  return ids;
}
