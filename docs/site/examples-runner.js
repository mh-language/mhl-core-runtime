(() => {
  'use strict';

  if (!window.Worker || !window.WebAssembly) return;
  const sharedRunner = new window.MhlBrowserRunner();
  const controls = document.querySelectorAll('[data-example-run], [data-example-runner] :is(button, input, select)');
  const messages = {
    loading: ['Loading MHL…', 'Carregando o MHL…'],
    running: ['Running…', 'Executando…'],
    testing: ['Running tests…', 'Executando os testes…'],
    resuming: ['Resuming…', 'Retomando…'],
    completed: ['Execution completed', 'Execução concluída'],
    passed: ['Tests completed', 'Testes concluídos'],
    failed: ['Tests failed', 'Testes com falhas'],
    paused: ['Waiting for a decision', 'Aguardando decisão'],
    broke: ['Execution ended by break', 'Execução encerrada por break'],
    invalid: ['MHL diagnostics', 'Diagnósticos do MHL'],
    error: ['Execution error', 'Erro na execução'],
    unavailable: ['Runtime unavailable. Try again.', 'Runtime indisponível. Tente novamente.'],
    timeout: ['Execution timed out.', 'O tempo limite da execução foi atingido.'],
    result: ['Result', 'Resultado'],
  };
  const translate = key => messages[key][document.documentElement.lang === 'pt-BR' ? 1 : 0];
  let busy = false;

  document.querySelectorAll('[data-example-code]').forEach(card => {
    const code = document.getElementById(card.dataset.exampleCode);
    const button = card.querySelector('[data-example-run]');
    const panel = card.querySelector('[data-example-runner]');
    const fields = [...panel.querySelectorAll('[data-example-input]')];
    const test = panel.querySelector('[data-example-test]');
    const decisions = panel.querySelector('[data-example-decision]');
    const disclosure = panel.querySelector('.example-run-result');
    // Keep the approval checkpoint alive when another card runs.
    const runner = decisions ? new window.MhlBrowserRunner() : sharedRunner;
    const status = panel.querySelector('.example-run-status');
    const output = panel.querySelector('.example-run-output');
    let phase;
    let result;

    function paint() {
      panel.hidden = !fields.length && !phase;
      disclosure.hidden = !phase;
      status.textContent = phase
        ? [translate(phase), result?.reason].filter(Boolean).join(' · ')
        : '';
      if (decisions) decisions.hidden = phase !== 'paused';

      const findings = result?.findings?.map(finding =>
        `${finding.Line}:${finding.Column} · ${finding.Message}`).join('\n');
      const vars = result?.vars && Object.keys(result.vars).length
        ? translate('result') + '\n' + JSON.stringify(result.vars, null, 2)
        : '';
      output.textContent = [result?.log?.trimEnd(), result?.error, findings, vars].filter(Boolean).join('\n\n');
      output.hidden = !output.textContent;
    }

    async function run(mode, decision) {
      const resume = decision !== undefined;
      if (busy || (resume && phase !== 'paused')) return;
      busy = true;
      controls.forEach(control => { control.disabled = true; });
      const inputs = Object.fromEntries(fields.map(field => [field.name, field.value]));
      const running = resume ? 'resuming' : mode === 'test' ? 'testing' : 'running';
      result = undefined;
      phase = runner.loaded ? running : 'loading';
      disclosure.open = true;
      paint();
      try {
        result = await runner.run({source: code.dataset.raw ?? code.textContent, mode, inputs, resume, decision}, () => {
          phase = running;
          paint();
        });
        phase = result.fatal ? 'unavailable' : mode === 'test' && result.state === 'completed' ? 'passed' : result.state;
      } catch (error) {
        phase = error.code === 'timeout' ? 'timeout' : 'unavailable';
      } finally {
        if (decisions && phase !== 'paused') runner.reset();
        busy = false;
        controls.forEach(control => { control.disabled = false; });
        paint();
      }
    }

    fields.forEach(field => field.addEventListener('input', () => {
      result = phase = undefined;
      paint();
    }));
    button.addEventListener('click', () => run('run'));
    test?.addEventListener('click', () => run('test'));
    decisions?.querySelectorAll('[data-decision]').forEach(choice => {
      choice.addEventListener('click', () => run('run', choice.dataset.decision === 'true'));
    });
    document.addEventListener('mhl:language', paint);
    button.hidden = false;
    paint();
  });
})();
