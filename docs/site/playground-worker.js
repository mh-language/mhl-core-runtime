"use strict";

let engine;
let running = false;

function fatal(error) {
  self.postMessage({state: "error", error: String(error), fatal: true});
}

async function start() {
  importScripts("assets/playground/wasm_exec.js");
  const response = await fetch("assets/playground/mhl.wasm");
  if (!response.ok) throw new Error("mhl.wasm: HTTP " + response.status);
  const go = new Go();
  const {instance} = await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject);

  // The editor can execute locally but cannot make requests with this origin's
  // permissions, even if the loaded program declares an HTTP transport.
  self.fetch = () => Promise.reject(new Error("Network access requires the local MHL CLI."));
  go.run(instance).then(() => fatal("MHL runtime exited."), fatal);
  if (typeof self.runMHL !== "function") throw new Error("MHL runtime did not start.");
  self.postMessage({ready: true});
}

self.onmessage = async ({data}) => {
  if (running) return;
  running = true;
  try {
    await (engine ??= start());
    self.runMHL(JSON.stringify(data), reply => {
      running = false;
      self.postMessage(JSON.parse(reply));
    });
  } catch (error) {
    fatal(error);
  }
};
