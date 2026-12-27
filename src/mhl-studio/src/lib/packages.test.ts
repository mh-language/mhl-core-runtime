import { describe, expect, it } from "vitest";
import { missingPackages } from "./packages";

describe("missingPackages", () => {
  it("reads the ids the runtime's warnings name, once each", () => {
    const warn = (id: string) => ({ message: `extension mcp Files: no installed extension serves kind "mcp"; install the official package with \`mhl extension install ${id}\`` });
    expect(missingPackages([warn("mhl.mcp"), { message: "undefined variable x" }, warn("mhl.state.postgres"), warn("mhl.mcp")])).toEqual(["mhl.mcp", "mhl.state.postgres"]);
  });
  it("is empty without such a warning, and takes nothing that is not an id", () => {
    expect(missingPackages([])).toEqual([]);
    expect(missingPackages([{ message: "run `mhl extension install --force x`" }, { message: "mhl extension install mhl.mcp" }])).toEqual([]);
  });
});
