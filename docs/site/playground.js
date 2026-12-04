(function () {
  "use strict";
  const english = document.documentElement.lang === "en";
  const locale = english ? "en" : "pt-BR";
  const t = (pt, en) => english ? en : pt;
  const storageKey = english ? "mhl-playground-v2-en" : "mhl-playground-v2";
  const lessons = window.MhlLessons;
  const core = window.MhlPlayground;
  const $ = selector => document.querySelector(selector);
  const editor = $("#editor");
  let storage;
  try { storage = window.localStorage; } catch { /* Editing remains available. */ }
  document.querySelectorAll('.site-menu a, .topbar .brand').forEach(link => {
    link.addEventListener('click', () => {
      try { storage.setItem('mhl-lang', english ? 'en' : 'pt'); } catch { /* Links still work. */ }
    });
  });
  const state = core.readState(storage, lessons, storageKey);
  let current = lessons.findIndex(lesson => lesson.id === state.current);
  let saveTimer;
  let tabInserts = false;
  let undoEntries = [];
  let historyIndex = 0;
  let restoring = false;
  let previousValue = "";
  let worker;
  let pending;
  let paused;
  const runStatus = $("#run-status");
  const runOutput = $("#run-output");
  const runMode = $("#run-mode");
  const runInputs = $("#run-inputs");
  const runDecision = $("#run-decision");

  function save() {
    clearTimeout(saveTimer);
    try {
      storage.setItem(storageKey, JSON.stringify(state));
      $("#save-status").textContent = t("Rascunho salvo neste navegador", "Draft saved in this browser");
    } catch {
      $("#save-status").textContent = t("Rascunho só nesta aba; baixe para guardar", "Draft kept in this tab only; download to save");
    }
  }
  function changed() { return editor.value !== lessons[current].code; }
  function syncEditor() {
    $("#highlight code").innerHTML = core.highlight(editor.value) + "\n";
    const count = editor.value.split("\n").length;
    $("#line-numbers").textContent = Array.from({length: count}, (_, i) => i + 1).join("\n") + "\n";
    $("#edit-badge").textContent = changed() ? t("Editado", "Edited") : "Original";
    $("#reset-button").disabled = !changed();
    const before = editor.value.slice(0, editor.selectionStart).split("\n");
    $("#cursor-position").textContent = "Ln " + before.length + ", Col " + (before.at(-1).length + 1);
    syncScroll();
  }
  function syncScroll() {
    $("#highlight").scrollTop = editor.scrollTop;
    $("#highlight").scrollLeft = editor.scrollLeft;
    $("#line-numbers").scrollTop = editor.scrollTop;
  }
  function remember() {
    if (changed()) state.drafts[lessons[current].id] = editor.value;
    else delete state.drafts[lessons[current].id];
    $("#save-status").textContent = t("Salvando…", "Saving…");
    clearTimeout(saveTimer);
    saveTimer = setTimeout(save, 300);
  }
  function input() {
    if (!restoring && editor.value !== previousValue) {
      undoEntries.splice(historyIndex + 1);
      undoEntries.push({ value: editor.value, position: editor.selectionStart });
      if (undoEntries.length > 100) undoEntries.shift();
      historyIndex = undoEntries.length - 1;
    }
    const sourceChanged = previousValue !== editor.value;
    previousValue = editor.value;
    syncEditor(); remember();
    if (sourceChanged) resetExecution(t("Código editado. Execute para ver a saída.", "Code edited. Run it to see the output."));
    reference();
  }
  function undo(direction) {
    const next = historyIndex + direction;
    if (next < 0 || next >= undoEntries.length) return;
    historyIndex = next;
    editor.value = undoEntries[next].value;
    editor.setSelectionRange(undoEntries[next].position, undoEntries[next].position);
    restoring = true; input(); restoring = false;
  }
  function reference() {
    $("#output").textContent = lessons[current].result;
    $("#reference-status").textContent = t("Referência do exemplo original.", "Original example reference.");
  }
  function showFindings(findings) {
    const list = $("#diagnostic-list");
    list.replaceChildren();
    const lines = editor.value.split("\n");
    for (const finding of findings) {
      const category = finding.Severity === "warning" ? t("Aviso", "Warning") : t("Erro", "Error");
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = `${category} · ${finding.Line}:${finding.Column} · ${finding.Message}`;
      button.addEventListener("click", () => {
        const before = lines.slice(0, finding.Line - 1).reduce((length, line) => length + line.length + 1, 0);
        const column = [...(lines[finding.Line - 1] ?? "")].slice(0, Math.max(0, finding.Column - 1)).join("").length;
        const offset = before + column;
        editor.focus();
        editor.setSelectionRange(offset, offset + 1);
        editor.scrollTop = Math.max(0, (finding.Line - 3) * parseFloat(getComputedStyle(editor).lineHeight));
        syncEditor();
      });
      list.append(button);
    }
    $("#diagnostic").textContent = findings.length ? t("Diagnósticos do MHL", "MHL diagnostics") : "";
  }
  function updateRunControls() {
    $("#run-button").disabled = !!pending;
    $("#resume-button").hidden = !paused;
    $("#resume-button").disabled = !!pending;
    runMode.disabled = !!pending;
    runInputs.disabled = !!pending || runMode.value === "test";
    runDecision.disabled = !!pending;
    $("#decision-field").hidden = !paused?.awaiting;
  }
  function resetExecution(message) {
    if (pending || paused) {
      clearTimeout(pending?.timer);
      worker?.terminate();
      worker = pending = paused = undefined;
    }
    showFindings([]);
    runStatus.textContent = message;
    runOutput.textContent = "";
    runOutput.hidden = true;
    updateRunControls();
  }
  function stopTimedOutRun() {
    resetExecution(t("Tempo limite atingido. A execução foi interrompida.", "Time limit reached. Execution stopped."));
  }
  function receiveResult(result) {
    if (!pending) return;
    if (result.ready) {
      clearTimeout(pending.timer);
      pending.timer = setTimeout(stopTimedOutRun, 10000);
      runStatus.textContent = pending.resume ? t("Retomando…", "Resuming…") : t("Executando…", "Running…");
      return;
    }
    const wasResume = pending.resume;
    clearTimeout(pending.timer);
    pending = undefined;
    if (result.fatal) {
      worker.terminate();
      worker = paused = undefined;
    } else if (result.state === "paused") {
      paused = result;
      if (result.awaiting) {
        runDecision.value = "";
        $("#decision-label").textContent = (result.awaiting.name || t("Decisão", "Decision")) + " (" + result.awaiting.type + ", JSON)";
        $("#decision-field").title = result.awaiting.description || "";
      }
      if (result.awaitingInputs) $("#run-options").open = true;
    } else if (!(wasResume && result.state === "error")) {
      paused = undefined;
    }
    updateRunControls();
    showFindings(result.findings ?? []);
    const status = {
      completed: t("Execução concluída", "Execution completed"),
      failed: t("Testes com falhas", "Tests failed"),
      invalid: t("Corrija os diagnósticos abaixo do editor", "Review the diagnostics below the editor"),
      paused: t("Execução pausada", "Execution paused"),
      broke: t("Execução encerrada por break", "Execution ended by break"),
      error: result.fatal ? t("Runtime indisponível. Tente executar novamente.", "Runtime unavailable. Try running again.") : t("Erro na execução", "Execution error")
    };
    const details = [
      status[result.state],
      result.reason == null ? "" : String(result.reason),
      result.awaitingInputs?.inputs.join(", "),
      result.iterations ? result.iterations + t(" iteração(ões)", " iteration(s)") : ""
    ];
    runStatus.textContent = details.filter(Boolean).join(" · ");
    const vars = result.vars && Object.keys(result.vars).length
      ? t("Resultado", "Result") + "\n" + JSON.stringify(result.vars, null, 2)
      : "";
    runOutput.textContent = [result.log?.trimEnd(), result.error, vars].filter(Boolean).join("\n\n");
    runOutput.hidden = !runOutput.textContent;
  }
  function execute(resume = false) {
    if (pending || (resume && !paused)) return;
    if (!editor.value.trim()) {
      runStatus.textContent = t("Digite código MHL para executar.", "Enter MHL code to run.");
      return;
    }
    let inputs = {};
    let decision;
    if (runMode.value === "run") {
      try {
        inputs = JSON.parse(runInputs.value.trim() || "{}");
        if (!inputs || typeof inputs !== "object" || Array.isArray(inputs)) throw new Error();
      } catch {
        runStatus.textContent = t('As entradas precisam ser um objeto JSON, como {"score": 8}.', 'Inputs must be a JSON object, such as {"score": 8}.');
        $("#run-options").open = true;
        runInputs.focus();
        return;
      }
    }
    if (resume && paused.awaiting) {
      try {
        decision = JSON.parse(runDecision.value);
      } catch {
        runStatus.textContent = t("Informe a decisão em JSON para retomar.", "Enter the decision as JSON to resume.");
        runDecision.focus();
        return;
      }
    }
    if (!resume) paused = undefined;
    try {
      const loaded = !!worker;
      if (!worker) {
        const instance = new Worker("playground-worker.js");
        worker = instance;
        instance.onmessage = ({data}) => {
          if (worker === instance) receiveResult(data);
        };
        instance.onerror = event => {
          if (worker === instance) receiveResult({state: "error", error: event.message, fatal: true});
        };
      }
      const timer = setTimeout(stopTimedOutRun, loaded ? 10000 : 30000);
      pending = {resume, timer};
      runStatus.textContent = !loaded ? t("Carregando o runtime MHL…", "Loading the MHL runtime…")
        : resume ? t("Retomando…", "Resuming…") : t("Executando…", "Running…");
      runOutput.hidden = true;
      showFindings([]);
      updateRunControls();
      worker.postMessage({source: editor.value, mode: runMode.value, inputs, resume, decision});
    } catch (error) {
      worker?.terminate();
      clearTimeout(pending?.timer);
      worker = pending = paused = undefined;
      updateRunControls();
      runStatus.textContent = t("Falha ao iniciar o runtime. Abra o playground por HTTP.", "Could not start the runtime. Open the playground over HTTP.");
    }
  }
  function renderNav() {
    const query = $("#lesson-search").value.toLocaleLowerCase(locale).trim();
    const list = $("#lesson-list");
    list.replaceChildren();
    let lastGroup = "", count = 0;
    for (const [index, lesson] of lessons.entries()) {
      if (query && ![lesson.title, lesson.group, lesson.description, ...lesson.concepts].join(" ").toLocaleLowerCase(locale).includes(query)) continue;
      count++;
      if (lesson.group !== lastGroup) {
        const label = document.createElement("h3");
        label.className = "nav-group"; label.textContent = lesson.group;
        list.append(label); lastGroup = lesson.group;
      }
      const button = document.createElement("button");
      button.className = "lesson-button" + (index === current ? " active" : "");
      button.type = "button";
      if (index === current) button.setAttribute("aria-current", "step");
      const completed = state.completed.includes(lesson.id);
      button.innerHTML = '<span class="lesson-number">' + String(index + 1).padStart(2, "0") +
        '</span><span>' + core.escapeHtml(lesson.title) + '</span><span class="lesson-check" aria-hidden="true">' + (completed ? "✓" : "") + "</span>";
      button.setAttribute("aria-label", lesson.title + (completed ? t(", concluída", ", completed") : ""));
      button.addEventListener("click", () => loadLesson(index, true));
      list.append(button);
    }
    if (!count) list.textContent = t("Nenhuma etapa encontrada.", "No lessons found.");
  }
  function progress() {
    const completed = state.completed.includes(lessons[current].id);
    $("#complete-button").textContent = completed ? t("✓ Etapa concluída", "✓ Lesson completed") : t("Marcar como concluída", "Mark as completed");
    $("#complete-button").setAttribute("aria-pressed", String(completed));
    $("#progress-label").textContent = state.completed.length + t(" de ", " of ") + lessons.length + t(" concluídas", " completed");
    const percent = Math.round(state.completed.length / lessons.length * 100);
    $("#progress-percent").textContent = percent + "%";
    $("#progress-bar").style.width = percent + "%";
    $("#progress-track").setAttribute("aria-valuenow", String(state.completed.length));
    $("#progress-track").setAttribute("aria-valuemax", String(lessons.length));
    $("#step-dots").textContent = t("Etapa ", "Lesson ") + (current + 1) + " / " + lessons.length;
  }
  function loadLesson(index, focus = false) {
    current = index;
    const lesson = lessons[index];
    state.current = lesson.id;
    $("#language-switch").href = (english ? "playground.html" : "playground-en.html") + "#" + lesson.id;
    $("#lesson-kicker").textContent = lesson.group;
    $("#lesson-title").textContent = lesson.title;
    $("#lesson-description").textContent = lesson.description;
    $("#file-name").textContent = lesson.file;
    $("#concepts").innerHTML = lesson.concepts.map(item => '<span class="concept">' + core.escapeHtml(item) + "</span>").join("");
    $("#tip").innerHTML = t("<strong>O que observar</strong><ul>", "<strong>What to notice</strong><ul>") + lesson.notes.map(note => "<li>" + core.escapeHtml(note) + "</li>").join("") + "</ul>";
    $("#challenge").textContent = lesson.challenge;
    $("#requirements").textContent = lesson.requirements;
    $("#source-link").href = "https://github.com/mh-language/mhl-core-runtime/blob/main/" + lesson.source;
    $("#source-link").textContent = t("Exemplo em sample/ ↗", "Example in sample/ ↗");
    $("#cli-command").textContent = "mhl lint " + lesson.file +
      (lesson.mode === "run" ? "\nmhl run " + lesson.file + (lesson.args ? " " + lesson.args : "") + " --dry-run" : "") +
      "\nmhl " + lesson.mode + " " + lesson.file + (lesson.args ? " " + lesson.args : "") +
      (lesson.resume ? "\n" + lesson.resume : "");
    editor.value = state.drafts[lesson.id] ?? lesson.code;
    previousValue = editor.value;
    undoEntries = [{ value: editor.value, position: 0 }];
    historyIndex = 0;
    editor.setSelectionRange(0, 0);
    editor.scrollTop = 0; editor.scrollLeft = 0;
    runMode.value = lesson.mode;
    runInputs.value = JSON.stringify(lesson.inputs ?? {}, null, 2);
    $("#run-options").open = !!lesson.inputs || lesson.mode === "test";
    resetExecution(lesson.external
      ? t("Conecte os serviços externos pela CLI.", "Connect to external services through the CLI.")
      : t("Execute o código para ver a saída.", "Run the code to see the output."));
    $("#previous-button").disabled = index === 0;
    $("#next-button").disabled = index === lessons.length - 1;
    $("#reference-details").open = !lesson.external;
    syncEditor(); reference(); renderNav(); progress(); save();
    if (location.hash !== "#" + lesson.id) window.history.replaceState(null, "", "#" + lesson.id);
    if (focus) {
      const heading = $("#lesson-title");
      heading.focus({ preventScroll: true });
      const box = heading.getBoundingClientRect();
      if (box.top < 0 || box.bottom > innerHeight) heading.scrollIntoView({block: "start"});
      const active = $("#lesson-list .active");
      // Keep the active lesson visible in the horizontal mobile navigation.
      if (active && getComputedStyle($("#lesson-list")).display === "flex") {
        $("#lesson-list").scrollLeft = active.offsetLeft - $("#lesson-list").offsetLeft;
      }
    }
  }
  async function copy(value, button) {
    const label = button.textContent;
    try {
      if (!navigator.clipboard?.writeText) throw new Error("clipboard unavailable");
      await navigator.clipboard.writeText(value);
      button.textContent = t("Copiado ✓", "Copied ✓");
      setTimeout(() => { button.textContent = label; }, 1400);
    } catch {
      $("#diagnostic").textContent = t("Cópia automática indisponível. Selecione o texto e use Ctrl/Cmd+C.", "Automatic copy unavailable. Select the text and use Ctrl/Cmd+C.");
      if (button.id === "copy-button") { editor.focus(); editor.select(); }
    }
  }
  editor.addEventListener("input", input);
  editor.addEventListener("scroll", syncScroll);
  editor.addEventListener("select", syncEditor);
  editor.addEventListener("keydown", event => {
    if (event.isComposing) return;
    const command = event.metaKey || event.ctrlKey;
    if (command && (event.key.toLowerCase() === "z" || event.key.toLowerCase() === "y")) {
      event.preventDefault();
      undo(event.shiftKey || event.key.toLowerCase() === "y" ? 1 : -1); return;
    }
    if (command && event.key === "Enter") { event.preventDefault(); execute(); return; }
    if (event.key === "Enter") {
      event.preventDefault();
      const start = editor.selectionStart;
      const line = editor.value.slice(0, start).split("\n").at(-1);
      const indent = line.match(/^\s*/)[0];
      const opensBlock = line.trimEnd().endsWith("{");
      const insertion = "\n" + indent + (opensBlock ? "    " : "");
      const closesBlock = opensBlock && editor.value[editor.selectionEnd] === "}";
      editor.setRangeText(insertion + (closesBlock ? "\n" + indent : ""), start, editor.selectionEnd, "end");
      editor.setSelectionRange(start + insertion.length, start + insertion.length);
      input();
      return;
    }
    if (event.key === "Escape") { tabInserts = false; $("#indent-toggle").checked = false; }
    if (event.key === "Tab" && tabInserts) {
      event.preventDefault();
      const start = editor.selectionStart, end = editor.selectionEnd;
      if (event.shiftKey || start !== end) {
        const lineStart = editor.value.lastIndexOf("\n", start - 1) + 1;
        const selected = editor.value.slice(lineStart, end);
        const replacement = selected.split("\n").map(line => event.shiftKey ? line.replace(/^( {1,4}|\t)/, "") : "    " + line).join("\n");
        editor.setRangeText(replacement, lineStart, end, "select");
      } else editor.setRangeText("    ", start, end, "end");
      input();
    }
  });
  $("#indent-toggle").addEventListener("change", event => { tabInserts = event.target.checked; });
  $("#run-button").addEventListener("click", () => execute());
  $("#resume-button").addEventListener("click", () => execute(true));
  runMode.addEventListener("change", () => resetExecution(t("Modo alterado. Execute para ver a saída.", "Mode changed. Run it to see the output.")));
  $("#reset-button").addEventListener("click", () => {
    editor.value = lessons[current].code; editor.scrollTop = 0; input();
    $("#diagnostic").textContent = t("Original restaurado. Ctrl/Cmd+Z desfaz.", "Original restored. Ctrl/Cmd+Z to undo.");
  });
  $("#copy-button").addEventListener("click", event => copy(editor.value, event.currentTarget));
  $("#copy-cli").addEventListener("click", event => copy($("#cli-command").textContent, event.currentTarget));
  $("#download-button").addEventListener("click", () => {
    const url = URL.createObjectURL(new Blob([editor.value + "\n"], { type: "text/plain;charset=utf-8" }));
    const link = document.createElement("a");
    link.href = url; link.download = lessons[current].file; document.body.append(link); link.click(); link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  });
  $("#previous-button").addEventListener("click", () => loadLesson(current - 1, true));
  $("#next-button").addEventListener("click", () => loadLesson(current + 1, true));
  $("#lesson-search").addEventListener("input", renderNav);
  $("#complete-button").addEventListener("click", () => {
    const id = lessons[current].id;
    state.completed = state.completed.includes(id) ? state.completed.filter(value => value !== id) : [...state.completed, id];
    progress(); renderNav(); save();
  });
  $("#theme-toggle").addEventListener("click", () => {
    const dark = document.documentElement.classList.toggle("dark");
    $("#theme-toggle").setAttribute("aria-pressed", String(dark));
    try { storage.setItem("mhl-theme", dark ? "dark" : "light"); } catch { /* Theme still works. */ }
  });
  let theme;
  try { theme = storage.getItem("mhl-theme"); } catch { /* Use system preference. */ }
  const dark = theme === "dark" || (!theme && matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.classList.toggle("dark", dark);
  $("#theme-toggle").setAttribute("aria-pressed", String(dark));
  window.addEventListener("pagehide", save);
  window.addEventListener("hashchange", () => {
    const index = lessons.findIndex(lesson => "#" + lesson.id === location.hash);
    if (index >= 0) loadLesson(index, true);
  });
  const linked = lessons.findIndex(lesson => "#" + lesson.id === location.hash);
  loadLesson(linked >= 0 ? linked : current);
})();
