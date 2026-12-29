// Keel live reload. Development only: this file is embedded only in binaries
// built with the keeldev tag, and the page only links it in development.
(function () {
  "use strict";
  var startId = null;

  function connect() {
    var stream = new EventSource("/dev/reload");

    // The server sends its start ID on connect. A different ID after a
    // reconnect means the server restarted with new code.
    stream.addEventListener("hello", function (event) {
      if (startId !== null && startId !== event.data) {
        window.location.reload();
        return;
      }
      startId = event.data;
    });

    // Sent when CSS or another asset was rebuilt without a restart.
    stream.addEventListener("reload", function () {
      window.location.reload();
    });

    stream.onerror = function () {
      stream.close();
      window.setTimeout(connect, 300);
    };
  }

  connect();
})();
