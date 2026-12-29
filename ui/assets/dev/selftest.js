// Keel component self-test. Development only: this file is embedded only in
// binaries built with the keeldev tag, and only /kitchen-sink/selftest links
// it. It drives the real components on the kitchen sink page in a real
// browser, shows what it found at the foot of the page, and posts it to the
// Go test that started the browser. Open /kitchen-sink/selftest by hand to
// run it in any browser.
(function () {
  'use strict';

  var results = [];
  var violations = [];

  document.addEventListener('securitypolicyviolation', function (event) {
    violations.push(event.violatedDirective + ' blocked ' + (event.blockedURI || 'inline'));
  });
  // Violations from before this file ran (an inline style in the markup,
  // say) are kept by the browser and handed over here.
  if (window.ReportingObserver) {
    try {
      new ReportingObserver(function (reports) {
        reports.forEach(function (report) {
          var body = report.body || {};
          violations.push((body.effectiveDirective || 'policy') + ' blocked ' + (body.blockedURL || 'inline'));
        });
      }, { types: ['csp-violation'], buffered: true }).observe();
    } catch (e) {
      // No buffered reports in this browser; the listener above still runs.
    }
  }

  function check(name, pass, detail) {
    results.push({ name: name, ok: !!pass, detail: detail === undefined ? '' : String(detail) });
  }

  function wait(ms) {
    return new Promise(function (resolve) { window.setTimeout(resolve, ms); });
  }

  // frame waits for the browser to draw. Some events (a dialog's "close")
  // are delivered with a frame, and a headless browser fast-forwards timers
  // faster than it draws, so waiting on timers alone would give up too soon.
  function frame() {
    return new Promise(function (resolve) {
      window.requestAnimationFrame(function () { resolve(); });
    });
  }

  // until waits for fn to return something truthy, for at most ms.
  async function until(fn, ms) {
    var start = performance.now();
    for (;;) {
      var value = fn();
      if (value || performance.now() - start > ms) {
        return value;
      }
      await frame();
      await wait(20);
    }
  }

  function one(selector) { return document.querySelector(selector); }
  function all(selector) { return Array.prototype.slice.call(document.querySelectorAll(selector)); }
  function toasts() { return all('keel-toaster > keel-toast'); }
  function key(target, name) {
    target.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true }));
  }

  async function run() {
    // --- the page itself ---
    check('htmx loaded', typeof window.htmx === 'object' || typeof window.htmx === 'function');
    ['keel-modal', 'keel-confirm', 'keel-menu', 'keel-tabs', 'keel-toast', 'keel-toaster', 'keel-theme'].forEach(function (name) {
      check(name + ' is defined', !!customElements.get(name));
    });
    check('the stylesheet applies', getComputedStyle(document.body).backgroundColor !== 'rgba(0, 0, 0, 0)',
      getComputedStyle(document.body).backgroundColor);

    // --- theme switch ---
    var theme = one('keel-theme');
    check('the theme switch is shown once the script runs', theme && !theme.hidden);
    var light = getComputedStyle(document.body).backgroundColor;
    one('keel-theme [data-keel-theme-value="dark"]').click();
    check('choosing dark sets data-theme', document.documentElement.getAttribute('data-theme') === 'dark');
    var dark = getComputedStyle(document.body).backgroundColor;
    one('keel-theme [data-keel-theme-value="light"]').click();
    var forcedLight = getComputedStyle(document.body).backgroundColor;
    check('dark and light give different colours', dark !== forcedLight, dark + ' vs ' + forcedLight);
    check('the pressed button follows the choice',
      one('keel-theme [data-keel-theme-value="light"]').getAttribute('aria-pressed') === 'true' &&
      one('keel-theme [data-keel-theme-value="dark"]').getAttribute('aria-pressed') === 'false');
    one('keel-theme [data-keel-theme-value="system"]').click();
    check('choosing system removes data-theme', !document.documentElement.hasAttribute('data-theme'), light);
    // A box forced dark inside a light page really is dark.
    var forced = one('[data-theme="dark"].bg-surface, [data-theme="dark"]');
    check('an element can be forced dark', forced && getComputedStyle(forced).colorScheme === 'dark',
      forced && getComputedStyle(forced).colorScheme);

    // --- modal ---
    var modal = document.getElementById('sink-modal');
    one('#st-modal-open').click();
    check('the opener opens the modal', modal.open);
    check('focus moved into the modal', modal.contains(document.activeElement));
    modal.querySelector('[data-keel-close]').click();
    check('the close button closes the modal', !modal.open);
    await until(function () { return document.activeElement === one('#st-modal-open'); }, 1000);
    check('focus returned to the opener', document.activeElement === one('#st-modal-open'),
      document.activeElement && document.activeElement.id);

    // --- menu ---
    var menu = document.getElementById('sink-menu');
    var menuButton = one('[popovertarget="sink-menu"]');
    menuButton.scrollIntoView({ block: 'center' });
    menuButton.click();
    await until(function () { return menuButton.getAttribute('aria-expanded') === 'true'; }, 500);
    check('the menu opens from its button', menu.matches(':popover-open'));
    check('aria-expanded follows the menu', menuButton.getAttribute('aria-expanded') === 'true');
    var box = menu.getBoundingClientRect();
    var anchor = menuButton.getBoundingClientRect();
    check('the menu sits under its button', Math.abs(box.top - anchor.bottom) < 12 && Math.abs(box.left - anchor.left) < 12,
      'menu ' + Math.round(box.left) + ',' + Math.round(box.top) + ' button ' + Math.round(anchor.left) + ',' + Math.round(anchor.bottom));
    var items = Array.prototype.slice.call(menu.querySelectorAll('[role="menuitem"]'));
    check('opening the menu focuses its first item', document.activeElement === items[0]);
    key(menu, 'ArrowDown');
    check('ArrowDown moves to the next item', document.activeElement === items[1]);
    key(menu, 'End');
    check('End moves to the last item', document.activeElement === items[items.length - 1]);
    key(menu, 'ArrowDown');
    check('ArrowDown wraps to the first item', document.activeElement === items[0]);
    menu.hidePopover();
    await until(function () { return menuButton.getAttribute('aria-expanded') === 'false'; }, 500);
    check('aria-expanded follows the menu closing', menuButton.getAttribute('aria-expanded') === 'false');

    // --- tabs ---
    var tabs = all('keel-tabs [data-keel-tab]');
    var panels = all('keel-tabs [data-keel-panel]');
    check('tabs have the tab roles', tabs.length === 3 && tabs[0].getAttribute('role') === 'tab' &&
      panels[0].getAttribute('role') === 'tabpanel' && one('keel-tabs [data-keel-tablist]').getAttribute('role') === 'tablist');
    check('only the first panel shows', !panels[0].hidden && panels[1].hidden && panels[2].hidden);
    tabs[1].click();
    check('clicking a tab shows its panel', panels[0].hidden && !panels[1].hidden &&
      tabs[1].getAttribute('aria-selected') === 'true' && tabs[0].getAttribute('aria-selected') === 'false');
    tabs[1].focus();
    key(tabs[1], 'ArrowRight');
    check('ArrowRight selects the next tab', !panels[2].hidden && document.activeElement === tabs[2]);
    key(tabs[2], 'ArrowRight');
    check('ArrowRight wraps to the first tab', !panels[0].hidden && document.activeElement === tabs[0]);

    // --- toasts ---
    var before = toasts().length;
    document.body.dispatchEvent(new CustomEvent('keel:toast', {
      bubbles: true,
      detail: { messages: [{ k: 'success', t: 'Plain <b>text</b>' }, { k: 'nonsense', t: 'Odd kind' }, { k: 'error', t: '' }] }
    }));
    var shown = toasts();
    check('a toast event shows toasts', shown.length === before + 2, shown.length - before);
    var first = shown[shown.length - 2];
    check('toast text is text, never markup',
      first.querySelector('[data-keel-toast-text]').textContent === 'Plain <b>text</b>' && !first.querySelector('b'));
    check('an unknown kind becomes a notice', shown[shown.length - 1].getAttribute('data-kind') === 'notice');
    first.querySelector('[data-keel-dismiss]').click();
    await until(function () { return !first.isConnected; }, 1000);
    check('the dismiss button removes a toast', !first.isConnected);

    // --- htmx: a message from the server shows as a toast ---
    before = toasts().length;
    one('#st-toast').click();
    await until(function () { return toasts().length > before; }, 3000);
    var fromServer = toasts();
    check('a server message arrives as a toast', fromServer.length === before + 1 &&
      fromServer[fromServer.length - 1].textContent.indexOf('Your changes were saved.') >= 0,
      fromServer.length - before);

    // --- htmx: a failed request leaves the page alone and says so ---
    before = toasts().length;
    var keep = one('#st-fail-target').textContent;
    one('#st-fail').click();
    await until(function () { return toasts().length > before; }, 3000);
    var afterFail = toasts();
    check('a failed request shows an error toast', afterFail.length === before + 1 &&
      afterFail[afterFail.length - 1].getAttribute('data-kind') === 'error', afterFail.length - before);
    check('a failed request does not replace the page content', one('#st-fail-target') &&
      one('#st-fail-target').textContent === keep && !!one('#st-fail'));

    // --- htmx: confirm ---
    var confirm = one('keel-confirm dialog');
    var rows = all('#sink-people li');
    rows[0].querySelector('[data-st-delete]').click();
    await until(function () { return confirm.open; }, 1000);
    check('hx-confirm opens the confirm dialog', confirm.open);
    check('the dialog asks the question', one('[data-keel-confirm-text]').textContent.indexOf('Remove') === 0,
      one('[data-keel-confirm-text]').textContent);
    one('keel-confirm [data-keel-cancel]').click();
    await frame();
    await wait(300);
    await frame();
    check('Cancel sends nothing and keeps the row', !confirm.open && rows[0].isConnected);
    rows[1].querySelector('[data-st-delete]').click();
    await until(function () { return confirm.open; }, 1000);
    one('keel-confirm [data-keel-accept]').click();
    await until(function () { return !rows[1].isConnected; }, 3000);
    check('Continue sends the request and the row goes', !rows[1].isConnected && rows[0].isConnected && rows[2].isConnected);

    // --- htmx: a form answered with 422 shows its errors in place ---
    var form = document.getElementById('sink-form');
    form.requestSubmit();
    await until(function () { return document.getElementById('sink-form') !== form; }, 3000);
    var answered = document.getElementById('sink-form');
    check('a 422 answer replaces the form', answered && answered !== form);
    check('the answered form marks its invalid fields',
      answered && answered.querySelectorAll('[aria-invalid="true"]').length >= 3 &&
      answered.textContent.indexOf('Enter a name.') >= 0,
      answered && answered.querySelectorAll('[aria-invalid="true"]').length);

    // --- htmx: the table sorts in place ---
    var table = document.getElementById('sink-table');
    var firstName = one('#sink-table [data-st-name]').textContent;
    one('#sink-table thead a').click();
    await until(function () { return document.getElementById('sink-table') !== table; }, 3000);
    var sortedTable = document.getElementById('sink-table');
    check('a sort heading replaces the table through htmx', sortedTable && sortedTable !== table);
    check('the table is in the new order', one('#sink-table [data-st-name]').textContent !== firstName &&
      one('#sink-table th[aria-sort="descending"]') !== null,
      one('#sink-table [data-st-name]').textContent);
    check('only the table was replaced', document.getElementById('sink-modal') === modal);
    one('#sink-table nav a[rel="next"]').click();
    await until(function () { return document.getElementById('sink-table') !== sortedTable; }, 3000);
    check('a page link replaces the table through htmx', document.getElementById('sink-table') !== sortedTable &&
      one('#sink-table [aria-current="page"]').textContent.trim() === '2');

    // --- htmx: a modal loaded from the server opens when it arrives ---
    one('#st-modal-load').click();
    var loaded = await until(function () { return document.getElementById('sink-modal-loaded'); }, 3000);
    check('a modal from the server opens when it lands', loaded && loaded.open);
    if (loaded) {
      loaded.close();
      await until(function () { return !document.getElementById('sink-modal-loaded'); }, 1500);
      check('closing a loaded modal removes it', !document.getElementById('sink-modal-loaded'));
    }
  }

  // finish shows the results on the page, for a person running the
  // self-test by hand in any browser, and posts them to the address the Go
  // test listens on. Outside that test the address does not exist and the
  // request fails harmlessly.
  function finish() {
    check('no Content Security Policy violation', violations.length === 0, violations.join('; '));
    var failed = results.filter(function (r) { return !r.ok; });
    var out = document.getElementById('selftest-result');
    var lines = [failed.length ? failed.length + ' of ' + results.length + ' checks FAILED' : 'All ' + results.length + ' checks passed'];
    results.forEach(function (r) {
      lines.push((r.ok ? 'ok    ' : 'FAIL  ') + r.name + (r.detail && !r.ok ? '  [' + r.detail + ']' : ''));
    });
    out.textContent = lines.join('\n');
    out.hidden = false;
    out.setAttribute('data-done', 'true');
    out.scrollIntoView();
    window.fetch(window.location.pathname + '/report', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(results)
    }).catch(function () {});
  }

  run().catch(function (error) {
    check('the self-test ran to the end', false, error && error.stack ? error.stack : error);
  }).then(finish);
})();
