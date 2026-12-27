// Which of the files an agent just wrote the preview should show. A project
// laid out by the style guide has its workflow in one file and its tools,
// agents and types in others: a file without a workflow draws no diagram.

const FLOW = /^[ \t]*(?:(?:export|internal|loop|partial)[ \t]+)*(?:workflow|pipeline)[ \t]+[A-Za-z_]/m;

/** `text` declares a workflow or pipeline (comments and strings aside, a line starts one). */
export function declaresFlow(text: string): boolean {
  return FLOW.test(text.replace(/\/\/.*$/gm, ""));
}

/**
 * The file to show among `candidates` (in the order they were written): the
 * last one declaring a workflow. With none, the last candidate, unless a
 * file is already shown (`keep`): a change to a tool does not take the
 * diagram away.
 */
export async function pickFlowFile(candidates: string[], read: (path: string) => Promise<string>, keep: boolean): Promise<string | null> {
  for (const path of [...candidates].reverse()) {
    try {
      if (declaresFlow(await read(path))) return path;
    } catch {
      // deleted meanwhile: not a candidate
    }
  }
  return keep ? null : (candidates[candidates.length - 1] ?? null);
}
