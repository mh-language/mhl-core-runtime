(() => {
  'use strict';

  // A worker owns one MHL session. Reuse it to resume a paused run.
  window.MhlBrowserRunner = class {
    #worker;
    #pending;

    get loaded() { return !!this.#worker; }

    reset(error = new Error('Execution stopped.')) {
      this.#worker?.terminate();
      this.#worker = undefined;
      clearTimeout(this.#pending?.timer);
      this.#pending?.reject(error);
      this.#pending = undefined;
    }

    run(request, onReady) {
      if (this.#pending) return Promise.reject(new Error('An MHL execution is already running.'));
      return new Promise((resolve, reject) => {
        const loading = !this.#worker;
        const worker = this.#worker ??= new Worker('playground-worker.js');
        const timeout = () => this.reset(Object.assign(new Error('Execution timed out.'), { code: 'timeout' }));
        const pending = { reject, timer: setTimeout(timeout, loading ? 30000 : 10000) };
        this.#pending = pending;
        worker.onmessage = ({ data }) => {
          if (this.#pending !== pending) return;
          clearTimeout(pending.timer);
          if (data.ready) {
            pending.timer = setTimeout(timeout, 10000);
            onReady?.();
            return;
          }
          this.#pending = undefined;
          if (data.fatal) this.reset();
          resolve(data);
        };
        worker.onerror = event => {
          if (this.#worker !== worker) return;
          this.reset(new Error(event.message || 'Could not load the MHL worker.'));
        };
        try {
          worker.postMessage(request);
        } catch (error) {
          this.reset(error);
        }
      });
    }
  };
})();
