// Keel component self-test. Development only: this file is embedded only in
// binaries built with the keeldev tag, and only /kitchen-sink/selftest links
// it. It drives the real components on the kitchen sink page in a real
// browser, shows what it found at the foot of the page, and posts it to the
// Go test that started the browser. Open /kitchen-sink/selftest by hand to
// run it in any browser.
(function () {
  'use strict';

  // The test runs in two page loads. The second one only checks that the
  // theme chosen in the first survived the reload.
  var STAGE = /[?&]stage=2\b/.test(window.location.search) ? 2 : 1;
  var KEEP = 'keel-selftest';

  var results = [];
  var violations = [];
  var announced = [];

  // A message that is in the page when it loads must be put into the toast
  // region again after load, or a screen reader never announces it. Watch
  // for that from the start.
  var region = document.querySelector('keel-toaster');
  if (region && window.MutationObserver) {
    new MutationObserver(function (records) {
      records.forEach(function (record) {
        Array.prototype.forEach.call(record.addedNodes, function (node) {
          if (node.localName === 'keel-toast') {
            announced.push(node.textContent.trim());
          }
        });
      });
    }).observe(region, { childList: true });
  }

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

  // The Go fixture serves just the tokens. Check geometry when running
  // against a site with the full Tailwind stylesheet.
  function checkLayout() {
    var pager = one('#sink-table nav');
    if (getComputedStyle(one('main')).display !== 'flex') return;

    check('the page fits the viewport', document.documentElement.scrollWidth <= document.documentElement.clientWidth);
    var buttons = all('#buttons [data-theme="light"] button');
    check('button variants have the same height', buttons.every(function (button) {
      return button.offsetHeight === buttons[0].offsetHeight;
    }));

    var fields = all('#forms input[name^="s-"]');
    var first = fields[0].getBoundingClientRect();
    check('side-by-side inputs line up with or without messages', fields.every(function (field) {
      var box = field.getBoundingClientRect();
      return box.left === first.left || Math.abs(box.top - first.top) < 1;
    }));

    var middle = one('#sink-table nav ol');
    if (!middle.offsetWidth) middle = one('#sink-table nav p');
    var box = middle.getBoundingClientRect();
    var row = pager.getBoundingClientRect();
    check('the page indicator is centred', Math.abs(box.left + box.right - row.left - row.right) < 2);

    var menu = one('#layout details');
    if (menu.offsetWidth) {
      menu.open = true;
      var last = menu.querySelector('li:last-child a').getBoundingClientRect();
      var clipped = false;
      for (var el = menu.parentElement; el; el = el.parentElement) {
        if (getComputedStyle(el).overflowY !== 'visible' && el.getBoundingClientRect().bottom < last.bottom) {
          clipped = true;
        }
      }
      menu.open = false;
      check('the mobile menu is not clipped by its container', !clipped);
    }
  }

  function toasts() { return all('keel-toaster > keel-toast, [data-keel-toasts] > keel-toast'); }
  // clearToasts removes every toast on show, so that a step which counts
  // new ones is not thrown off by the limit on how many show at once.
  function clearToasts() {
    toasts().forEach(function (toast) { toast.remove(); });
  }
  // accept returns the accept button of the confirm dialog that is on show:
  // the ordinary one, or the red one for a destructive question.
  function accept() {
    return all('keel-confirm [data-keel-accept]').filter(function (button) { return !button.hidden; })[0];
  }
  function key(target, name) {
    target.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true }));
  }

  // click sends a click as a pointer would: event.detail is 1, where a
  // keyboard activation and element.click() give 0.
  function pointerClick(target, x, y) {
    target.dispatchEvent(new MouseEvent('click', {
      bubbles: true, cancelable: true, detail: 1, clientX: x || 0, clientY: y || 0
    }));
  }

  // stageTwo runs after the reload: the theme chosen before it must already
  // be on <html>, put there by theme.js before the page was painted.
  async function stageTwo() {
    try {
      results = JSON.parse(window.sessionStorage.getItem(KEEP) || '[]');
    } catch (e) {
      results = [];
    }
    window.sessionStorage.removeItem(KEEP);
    check('the first page load handed its results over', results.length > 40, results.length);
    check('the chosen theme survives a reload', document.documentElement.getAttribute('data-theme') === 'dark',
      document.documentElement.getAttribute('data-theme'));
    check('the switch shows the stored choice after a reload',
      one('keel-theme [data-keel-theme-value="dark"]').getAttribute('aria-pressed') === 'true');
    one('keel-theme [data-keel-theme-value="system"]').click();
    check('choosing system forgets the stored theme', window.localStorage.getItem('keel-theme') === null &&
      !document.documentElement.hasAttribute('data-theme'));
  }

  async function run() {
    if (STAGE === 2) {
      return stageTwo();
    }

    // --- a message that was in the page when it loaded ---
    var early = await until(function () {
      return announced.filter(function (t) { return t.indexOf('in the page when it loaded') >= 0; }).length;
    }, 2500);
    check('a message already in the page is put into the live region again after load', early > 0, announced.join(' | '));
    var fromPage = toasts().filter(function (t) { return t.textContent.indexOf('in the page when it loaded') >= 0; });
    check('that message is shown once', fromPage.length === 1, fromPage.length);
    if (fromPage[0]) {
      fromPage[0].querySelector('[data-keel-dismiss]').click();
      await until(function () { return !fromPage[0].isConnected; }, 1000);
    }

    // --- the page itself ---
    check('htmx loaded', typeof window.htmx === 'object' || typeof window.htmx === 'function');
    ['keel-modal', 'keel-confirm', 'keel-menu', 'keel-tabs', 'keel-toast', 'keel-toaster', 'keel-theme'].forEach(function (name) {
      check(name + ' is defined', !!customElements.get(name));
    });
    check('the stylesheet applies', getComputedStyle(document.body).backgroundColor !== 'rgba(0, 0, 0, 0)',
      getComputedStyle(document.body).backgroundColor);
    if (CSS.supports('scrollbar-gutter', 'stable')) {
      check('the page reserves the scrollbar gutter', getComputedStyle(document.documentElement).scrollbarGutter === 'stable');
    }
    checkLayout();

    // --- theme switch ---
    var theme = one('keel-theme');
    check('the theme switch is shown once the script runs', theme && !theme.hidden);
    if (window.matchMedia('(scripting: enabled)').matches) {
      // Recreate the pending state synchronously, before another frame is painted.
      var width = theme.offsetWidth;
      var height = theme.offsetHeight;
      theme.hidden = true;
      check('the pending theme switch reserves its space', getComputedStyle(theme).visibility === 'hidden' &&
        theme.offsetWidth === width && theme.offsetHeight === height);
      theme.hidden = false;

      var panel = document.createElement('div');
      panel.hidden = true;
      panel.textContent = 'Pending panel';
      document.body.appendChild(panel);
      check('ordinary hidden content takes no space', panel.offsetHeight === 0);
      panel.className = 'keel-reserve';
      var reserved = panel.offsetHeight;
      var invisible = getComputedStyle(panel).visibility === 'hidden';
      panel.hidden = false;
      check('a reserved block keeps its height when shown', invisible && reserved > 0 && panel.offsetHeight === reserved);
      panel.remove();
    }
    var light = getComputedStyle(document.body).backgroundColor;
    one('keel-theme [data-keel-theme-value="dark"]').click();
    check('choosing dark sets data-theme', document.documentElement.getAttribute('data-theme') === 'dark');
    if (CSS.supports('selector(:has(*))') && getComputedStyle(one('main')).display === 'flex') {
      var start = theme.firstElementChild;
      var chosen = theme.querySelector('[aria-pressed="true"]');
      var distance = Math.abs(chosen.getBoundingClientRect().left - start.getBoundingClientRect().left);
      var aligned = await until(function () {
        var highlight = getComputedStyle(start, '::before');
        return Math.abs(parseFloat(highlight.insetInlineStart) - distance) < 1 &&
          Math.abs(parseFloat(highlight.width) - chosen.getBoundingClientRect().width) < 1;
      }, 1000);
      check('the theme highlight lands on the selected icon', aligned);
    }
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
    // A toast raised while a modal is open must be usable: everything
    // outside an open modal is inert, so the region moves into it.
    var toaster = one('keel-toaster');
    await wait(300);
    document.body.dispatchEvent(new CustomEvent('keel:toast', {
      bubbles: true, detail: { messages: [{ k: 'error', t: 'Raised inside a modal' }] }
    }));
    var inModal = toasts().filter(function (t) { return t.textContent.indexOf('Raised inside a modal') >= 0; })[0];
    check('a toast raised while a modal is open lands inside the modal', !!inModal && modal.contains(inModal));
    if (inModal) {
      var dismiss = inModal.querySelector('[data-keel-dismiss]');
      var at = dismiss.getBoundingClientRect();
      var hit = document.elementFromPoint(at.left + at.width / 2, at.top + at.height / 2);
      check('that toast can be reached with the pointer', !!hit && inModal.contains(hit), hit && hit.localName);
      pointerClick(dismiss, at.left + 2, at.top + 2);
      await until(function () { return !inModal.isConnected; }, 1000);
      check('dismissing it removes the toast and leaves the modal open', !inModal.isConnected && modal.open);
    }
    // A toast still showing when the modal closes goes back to the page.
    document.body.dispatchEvent(new CustomEvent('keel:toast', {
      bubbles: true, detail: { messages: [{ k: 'error', t: 'Still showing at close' }] }
    }));
    modal.querySelector('[data-keel-close]').click();
    check('the close button closes the modal', !modal.open);
    var stay = await until(function () {
      return all('keel-toaster > keel-toast').filter(function (t) { return t.textContent.indexOf('Still showing at close') >= 0; })[0];
    }, 1000);
    check('a toast still showing returns to the page when the modal closes', !!stay && !one('[data-keel-toasts]'));
    if (stay) {
      stay.querySelector('[data-keel-dismiss]').click();
      await until(function () { return !stay.isConnected; }, 1000);
    }

    // A click on the backdrop closes a modal, but not in the instant it
    // opens: the second click of a double-click lands there.
    one('#st-modal-open').click();
    pointerClick(modal, 3, 3);
    check('a click on the backdrop right after opening is ignored', modal.open);
    await wait(500);
    pointerClick(modal, 3, 3);
    check('a later click on the backdrop closes the modal', !modal.open);
    await until(function () { return document.activeElement === one('#st-modal-open'); }, 1000);
    check('focus returned to the opener', document.activeElement === one('#st-modal-open'),
      document.activeElement && document.activeElement.id);

    // --- menu ---
    var menu = document.getElementById('sink-menu');
    var menuButton = one('[popovertarget="sink-menu"]');
    menuButton.scrollIntoView({ block: 'center' });
    menuButton.click();
    await frame();
    var firstLeft = menu.offsetLeft;
    var firstTop = menu.offsetTop;
    await until(function () { return menuButton.getAttribute('aria-expanded') === 'true'; }, 500);
    await frame();
    check('the menu stays at its first painted position', menu.offsetLeft === firstLeft && menu.offsetTop === firstTop);
    check('the menu opens from its button', menu.matches(':popover-open'));
    check('aria-expanded follows the menu', menuButton.getAttribute('aria-expanded') === 'true');
    var box = menu.getBoundingClientRect();
    var anchor = menuButton.getBoundingClientRect();
    var origin = getComputedStyle(menu).transformOrigin.split(' ');
    var centre = anchor.left + anchor.width / 2 - menu.offsetLeft;
    check('the menu grows from the button on its top edge',
      Math.abs(parseFloat(origin[0]) - Math.max(0, Math.min(centre, menu.offsetWidth))) <= 1 &&
      parseFloat(origin[1]) === 0, origin);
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
    menuButton.scrollIntoView({ block: 'end', behavior: 'instant' });
    var bottomAnchor = menuButton.getBoundingClientRect();
    if (bottomAnchor.top > menu.offsetHeight + 16 && bottomAnchor.bottom + menu.offsetHeight > window.innerHeight) {
      // Wait for the scroll handler to reposition the menu. Its old position
      // in the middle of the screen is also above the button.
      var flipped = await until(function () {
        return Math.abs(menu.offsetTop + menu.offsetHeight - bottomAnchor.top) < 12;
      }, 500);
      var pivot = getComputedStyle(menu).transformOrigin.split(' ');
      check('a menu above its button grows from its bottom edge',
        flipped && Math.abs(parseFloat(pivot[1]) - menu.offsetHeight) < 1, pivot);
    }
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

    // --- a loading button keeps its width ---
    var slow = one('#st-slow');
    var widthIdle = slow.getBoundingClientRect().width;
    slow.click();
    await until(function () { return slow.classList.contains('htmx-request'); }, 1000);
    await frame();
    check('a loading button shows its spinner while its request runs',
      getComputedStyle(slow.querySelector('.keel-busy')).display !== 'none', slow.className);
    check('and keeps its width', Math.abs(slow.getBoundingClientRect().width - widthIdle) < 1,
      widthIdle + ' -> ' + slow.getBoundingClientRect().width);
    await until(function () {
      return toasts().filter(function (t) { return t.textContent.indexOf('Done.') >= 0; }).length;
    }, 4000);
    clearToasts();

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

    // --- htmx: a request that gets no answer says so, once ---
    clearToasts();
    before = toasts().length;
    one('#st-drop').click();
    await until(function () { return toasts().length > before; }, 3000);
    await wait(200);
    var lost = toasts();
    check('a request that gets no answer shows one error toast', lost.length === before + 1 &&
      lost[0].getAttribute('data-kind') === 'error' && lost[0].textContent.indexOf('Could not reach the server') >= 0,
      lost.length - before);
    one('#st-drop').click();
    await wait(800);
    check('a second lost request does not stack a second copy', toasts().length === before + 1, toasts().length - before);
    clearToasts();

    // --- htmx: confirm ---
    var confirm = one('keel-confirm dialog');
    var rows = all('#sink-people li');
    rows[0].querySelector('[data-st-delete]').click();
    await until(function () { return confirm.open; }, 1000);
    check('hx-confirm opens the confirm dialog', confirm.open);
    check('the dialog asks the question', one('[data-keel-confirm-text]').textContent.indexOf('Remove') === 0,
      one('[data-keel-confirm-text]').textContent);
    var shownAccept = all('keel-confirm [data-keel-accept]').filter(function (button) { return !button.hidden; });
    check('a destructive question shows one button, the red one, named for the action',
      shownAccept.length === 1 && shownAccept[0].hasAttribute('data-keel-danger') && shownAccept[0].textContent.trim() === 'Remove',
      shownAccept.map(function (button) { return button.textContent.trim(); }).join(' | '));
    check('Cancel has the focus when the dialog opens', document.activeElement === one('keel-confirm [data-keel-cancel]'),
      document.activeElement && document.activeElement.textContent.trim());
    // The second click of a double-click arrives a few milliseconds after
    // the dialog opens. It must not answer the question.
    pointerClick(accept());
    check('a click on Continue in the instant the dialog opens is ignored', confirm.open && rows[0].isConnected);
    pointerClick(confirm, 2, 2);
    check('a click on the backdrop in that instant is ignored too', confirm.open);
    await wait(500);
    one('keel-confirm [data-keel-cancel]').click();
    await frame();
    await wait(300);
    await frame();
    check('Cancel sends nothing and keeps the row', !confirm.open && rows[0].isConnected);
    rows[1].querySelector('[data-st-delete]').click();
    await until(function () { return confirm.open; }, 1000);
    accept().click();
    await until(function () { return !rows[1].isConnected; }, 3000);
    check('Continue sends the request and the row goes', !rows[1].isConnected && rows[0].isConnected && rows[2].isConnected);

    // Closing the dialog without a button (Escape) is a "no".
    rows[2].querySelector('[data-st-delete]').click();
    await until(function () { return confirm.open; }, 1000);
    if (confirm.requestClose) {
      confirm.requestClose();
    } else {
      confirm.close();
    }
    await until(function () { return !confirm.open; }, 1000);
    await frame();
    await wait(300);
    check('closing the dialog without a button sends nothing', !confirm.open && rows[2].isConnected);

    // --- confirm on a plain form ---
    var plain = document.getElementById('sink-plain-form');
    var plainButton = document.getElementById('st-plain-submit');
    var sent = [];
    plain.addEventListener('submit', function (event) {
      // Reached only by a submit the confirm let through. Record it, then
      // stop the browser from really leaving the page.
      sent.push(event.submitter);
      event.preventDefault();
    });
    plainButton.click();
    await until(function () { return confirm.open; }, 1000);
    check('a plain form marked with Confirm asks first', confirm.open && sent.length === 0 &&
      one('[data-keel-confirm-text]').textContent === 'Archive this project?', sent.length);
    shownAccept = all('keel-confirm [data-keel-accept]').filter(function (button) { return !button.hidden; });
    check('an ordinary question after a destructive one shows the ordinary button, saying Continue again',
      shownAccept.length === 1 && !shownAccept[0].hasAttribute('data-keel-danger') && shownAccept[0].textContent.trim() === 'Continue',
      shownAccept.map(function (button) { return button.textContent.trim(); }).join(' | '));
    await wait(500);
    one('keel-confirm [data-keel-cancel]').click();
    await frame();
    await wait(100);
    check('Cancel does not send the plain form', sent.length === 0);
    plainButton.click();
    await until(function () { return confirm.open; }, 1000);
    await wait(500);
    accept().click();
    await until(function () { return sent.length > 0; }, 1000);
    check('Continue sends the plain form with the button that was pressed', sent.length === 1 && sent[0] === plainButton,
      sent.length);
    // The answer covers one submit only: the next one asks again.
    plainButton.click();
    await until(function () { return confirm.open; }, 1000);
    check('the next submit asks again', confirm.open && sent.length === 1, sent.length);
    // If the button disappears while the dialog is open, the form is still
    // sent, and the submit after that still asks.
    plainButton.remove();
    await wait(500);
    accept().click();
    await until(function () { return sent.length > 1; }, 1000);
    check('a form whose button went away is still sent', sent.length === 2, sent.length);
    plain.requestSubmit();
    await until(function () { return confirm.open; }, 1000);
    check('and the submit after that asks again', confirm.open && sent.length === 2, sent.length);
    await wait(500);
    one('keel-confirm [data-keel-cancel]').click();
    await frame();
    await wait(100);

    // An htmx form marked with Confirm (the wrong attribute for htmx, but
    // an easy mistake) must not be sent before the question is answered.
    var mixed = document.createElement('form');
    mixed.setAttribute('hx-post', '/kitchen-sink/toast?kind=warning');
    mixed.setAttribute('hx-swap', 'none');
    mixed.setAttribute('data-keel-confirm', 'Send the mixed form?');
    document.body.appendChild(mixed);
    window.htmx.process(mixed);
    clearToasts();
    before = toasts().length;
    mixed.requestSubmit();
    await until(function () { return confirm.open; }, 1000);
    await wait(600);
    check('an htmx form marked with Confirm is not sent before the answer', confirm.open && toasts().length === before,
      toasts().length - before);
    accept().click();
    await until(function () { return toasts().length > before; }, 3000);
    check('and is sent once after Continue', toasts().length === before + 1, toasts().length - before);
    mixed.remove();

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
    // Give just one copy of the boosted link a preload trigger. The
    // unmarked original must stay idle even on mouse-down or touch.
    var original = one('#sink-table thead a');
    var marked = original.cloneNode(true);
    marked.setAttribute('hx-preload', 'mouseover');
    original.after(marked);
    window.htmx.process(marked);
    // Count the requests for the link by watching fetch. The browser's own
    // record of a request (Resource Timing) only appears once the answer
    // has been read, and a preloaded answer is not read until the click.
    var sortCalls = 0;
    var realFetch = window.fetch;
    window.fetch = function (resource) {
      var url = typeof resource === 'string' ? resource : (resource && resource.url) || String(resource);
      if (new URL(url, location.href).href === original.href) sortCalls++;
      return realFetch.apply(this, arguments);
    };
    function sortRequests() {
      return sortCalls;
    }
    var baseline = sortRequests();
    original.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
    original.dispatchEvent(new Event('touchstart', { bubbles: true }));
    marked.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    await until(function () { return sortRequests() > baseline; }, 3000);
    check('hover preloads the marked link without changing the table',
      sortRequests() === baseline + 1 && document.getElementById('sink-table') === table,
      (sortRequests() - baseline) + ' request(s); table ' + (document.getElementById('sink-table') === table ? 'unchanged' : 'replaced'));
    marked.click();
    await until(function () { return document.getElementById('sink-table') !== table; }, 3000);
    var sortedTable = document.getElementById('sink-table');
    check('unmarked links stay idle and the click reuses the preload',
      sortRequests() === baseline + 1, sortRequests() - baseline);
    window.fetch = realFetch;
    check('a sort heading replaces the table through htmx', sortedTable && sortedTable !== table);
    check('the table is in the new order', one('#sink-table [data-st-name]').textContent !== firstName &&
      one('#sink-table th[aria-sort="descending"]') !== null,
      one('#sink-table [data-st-name]').textContent);
    check('only the table was replaced', document.getElementById('sink-modal') === modal);
    one('#sink-table nav a[rel="next"]').click();
    await until(function () { return document.getElementById('sink-table') !== sortedTable; }, 3000);
    check('a page link replaces the table through htmx', document.getElementById('sink-table') !== sortedTable &&
      one('#sink-table [aria-current="page"]').textContent.trim() === '2');

    // --- htmx: an error on a link that replaces part of the page ---
    // The table's links are boosted and select the table from the answer.
    // An error page has no table in it; the table must not vanish.
    var tableNow = document.getElementById('sink-table');
    var titleNow = document.title;
    var addressNow = window.location.href;
    clearToasts();
    before = toasts().length;
    var broken = one('#sink-table thead a');
    broken.setAttribute('href', '/kitchen-sink/error?status=500');
    broken.click();
    await until(function () { return toasts().length > before; }, 3000);
    await wait(200);
    check('an error on a boosted table link shows a toast', toasts().length === before + 1 &&
      toasts()[0].getAttribute('data-kind') === 'error', toasts().length - before);
    check('and leaves the table, the title and the address alone',
      document.getElementById('sink-table') === tableNow && document.title === titleNow && window.location.href === addressNow,
      document.title + ' ' + window.location.href);

    // --- htmx: a modal loaded from the server opens when it arrives ---
    one('#st-modal-load').click();
    var loaded = await until(function () { return document.getElementById('sink-modal-loaded'); }, 3000);
    check('a modal from the server opens when it lands', loaded && loaded.open);
    if (loaded) {
      loaded.close();
      await until(function () { return !document.getElementById('sink-modal-loaded'); }, 1500);
      check('closing a loaded modal removes it', !document.getElementById('sink-modal-loaded'));
    }

    // --- the theme survives a reload ---
    one('keel-theme [data-keel-theme-value="dark"]').click();
    window.sessionStorage.setItem(KEEP, JSON.stringify(results));
    window.location.replace(window.location.pathname + '?stage=2');
    return 'reloading';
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

  run().then(function (state) {
    if (state !== 'reloading') {
      finish();
    }
  }, function (error) {
    check('the self-test ran to the end', false, error && error.stack ? error.stack : error);
    finish();
  });
})();
