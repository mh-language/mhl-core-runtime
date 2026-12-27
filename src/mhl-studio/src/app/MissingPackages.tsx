// A bar over the diagram and the code when the open file declares an
// extension whose package the project does not have: says which, and
// installs it with the bundled runtime.
import { useState } from "react";
import { Download, LoaderCircle, PackageOpen } from "lucide-react";
import { ICON } from "../lib/icons";
import { missingPackages } from "../lib/packages";
import { installPackage } from "./controller";
import { useStore } from "./store";

export function MissingPackages() {
  const diagnostics = useStore((s) => s.diagnostics);
  const [busy, setBusy] = useState<string | null>(null);
  const ids = missingPackages(diagnostics);
  if (!ids.length) return null;
  const install = async (id: string) => {
    setBusy(id);
    try {
      await installPackage(id);
    } finally {
      setBusy(null);
    }
  };
  return (
    <div className="pkg-bar" role="status">
      <PackageOpen {...ICON} size={15} />
      <span className="pkg-text">
        This file uses {ids.length === 1 ? "a package" : "packages"} this project does not have yet. Without {ids.length === 1 ? "it" : "them"} the workflow fails when it runs.
      </span>
      {ids.map((id) => (
        <button key={id} className="btn small" disabled={busy !== null} onClick={() => void install(id)} title={`Runs mhl extension install ${id} in this folder, with the bundled runtime`}>
          {busy === id ? <LoaderCircle {...ICON} size={13} className="spin" /> : <Download {...ICON} size={13} />} Install <span className="mono">{id}</span>
        </button>
      ))}
    </div>
  );
}
