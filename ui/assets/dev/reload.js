// Keel's development server uses HTTP/1.1. Keep one event stream per
// origin so open tabs don't use up the browser's connections.
(() => {
  "use strict";

  const name = "keel-live-reload";
  let session;

  function start() {
    session = new AbortController();
    const { signal } = session;
    if (!navigator.locks || !window.BroadcastChannel) {
      listen(signal, () => location.reload());
      return;
    }

    const channel = new BroadcastChannel(name);
    channel.onmessage = () => location.reload();
    signal.addEventListener("abort", () => channel.close());

    // The next waiting tab takes over when the current one leaves.
    function reloadAll() {
      channel.postMessage("reload");
      location.reload();
    }
    navigator.locks.request(name, { signal }, () => listen(signal, reloadAll))
      .catch((error) => {
        if (!signal.aborted) throw error;
      });
  }

  function listen(signal, reload) {
    let startID, stream, retry;
    function connect() {
      stream = new EventSource("/dev/reload");
      stream.addEventListener("hello", ({ data }) => {
        // A different ID on reconnect means the dev server restarted.
        if (startID !== undefined && startID !== data) reload();
        startID = data;
      });
      stream.addEventListener("reload", reload);
      stream.onerror = () => {
        stream.close();
        retry = setTimeout(connect, 300);
      };
    }
    connect();
    // Keep the lock until pagehide, including across reconnects.
    return new Promise((release) => {
      signal.addEventListener("abort", () => {
        clearTimeout(retry);
        stream.close();
        release();
      });
    });
  }

  window.addEventListener("pagehide", () => session.abort());
  window.addEventListener("pageshow", (event) => {
    if (event.persisted) start();
  });
  start();
})();
