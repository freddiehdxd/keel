/*
 * Keel components: the behaviour of the modal, confirm dialog, dropdown
 * menu, tabs, toasts and theme switch.
 *
 * One file, no dependencies, no build step. The server renders all markup;
 * this file only adds behaviour to it. Each element below wraps native HTML
 * (<dialog>, [popover], links, buttons), so the page still makes sense when
 * this file has not loaded.
 *
 * Rules, enforced by a test: no eval, no HTML built from strings, no network
 * requests, and no storage except the one theme key.
 */
(function () {
  'use strict';

  if (!window.customElements) {
    return;
  }

  var THEME_KEY = 'keel-theme';
  var LEAVE_MS = 220;
  // For this long after a dialog opens, pointer clicks on its backdrop and
  // on the confirm dialog's buttons are ignored. The second click of a
  // double-click lands a few milliseconds after the first; without this it
  // would close a modal that just opened, or answer a question unread.
  var GUARD_MS = 400;
  var TOAST_MS = 6000;
  var MAX_TOASTS = 5;

  function list(nodes) {
    return Array.prototype.slice.call(nodes);
  }

  // closest is e.target.closest() for targets that are not elements.
  function closest(target, selector) {
    return target instanceof Element ? target.closest(selector) : null;
  }

  // ---- Modal -------------------------------------------------------------
  //
  //   <keel-modal>
  //     <dialog id="ID" class="keel-dialog" [data-keel-autoopen] [data-keel-remove]>…</dialog>
  //   </keel-modal>
  //
  // Any element with data-keel-open="ID" opens it; any element inside it with
  // data-keel-close closes it, as do Escape and a click on the backdrop. The
  // browser traps focus inside an open <dialog>. Focus goes back to the
  // control that opened it when it closes; the browser does that only when
  // the control had focus, and a click does not focus a button everywhere.

  var openers = new WeakMap();

  var openedAt = new WeakMap();

  function openDialog(dialog, opener) {
    if (dialog instanceof HTMLDialogElement && !dialog.open) {
      if (opener) {
        openers.set(dialog, opener);
      }
      openedAt.set(dialog, performance.now());
      dialog.showModal();
      settleToasts();
    }
  }

  // justOpened reports whether a pointer click arrived so soon after the
  // dialog opened that it must be the tail of the click that opened it.
  // Keyboard activation (event.detail is 0) is never ignored.
  function justOpened(dialog, event) {
    return event.detail > 0 && performance.now() - (openedAt.get(dialog) || 0) < GUARD_MS;
  }

  // "close" does not bubble, so it is caught on the way down.
  document.addEventListener('close', function (event) {
    if (!(event.target instanceof HTMLDialogElement)) {
      return;
    }
    settleToasts();
    var opener = openers.get(event.target);
    if (opener) {
      openers.delete(event.target);
      if (opener.isConnected) {
        opener.focus();
      }
    }
  }, true);

  document.addEventListener('click', function (event) {
    var opener = closest(event.target, '[data-keel-open]');
    if (opener) {
      var target = document.getElementById(opener.getAttribute('data-keel-open'));
      if (target instanceof HTMLDialogElement) {
        event.preventDefault();
        openDialog(target, opener);
      }
      return;
    }
    var closer = closest(event.target, '[data-keel-close]');
    if (closer) {
      var parent = closer.closest('dialog');
      if (parent) {
        parent.close();
      }
      return;
    }
    // A click on the backdrop lands on the dialog element itself, outside
    // its box.
    var dialog = event.target;
    if (dialog instanceof HTMLDialogElement && dialog.classList.contains('keel-dialog')) {
      var box = dialog.getBoundingClientRect();
      var inside = event.clientX >= box.left && event.clientX <= box.right &&
        event.clientY >= box.top && event.clientY <= box.bottom;
      if (!inside && !justOpened(dialog, event)) {
        dialog.close();
      }
    }
  });

  class KeelModal extends HTMLElement {
    connectedCallback() {
      var self = this;
      var dialog = this.querySelector('dialog');
      if (!dialog || this.keelReady) {
        return;
      }
      this.keelReady = true;
      // A modal that htmx loaded from the server opens as soon as it lands
      // in the page, and takes itself out again when it is closed.
      if (dialog.hasAttribute('data-keel-remove')) {
        dialog.addEventListener('close', function () {
          window.setTimeout(function () { self.remove(); }, LEAVE_MS);
        });
      }
      if (dialog.hasAttribute('data-keel-autoopen')) {
        openDialog(dialog);
      }
    }
  }

  // ---- Confirm -----------------------------------------------------------
  //
  //   <keel-confirm>
  //     <dialog role="alertdialog">
  //       <p data-keel-confirm-text></p>
  //       <button data-keel-cancel>…</button>
  //       <button data-keel-accept>…</button>
  //       <button data-keel-accept data-keel-danger hidden>…</button>
  //     </dialog>
  //   </keel-confirm>
  //
  // One per page, rendered by the layout. It asks before an htmx request
  // marked hx-confirm="…" and before a plain form marked data-keel-confirm="…"
  // is sent, in place of the browser's own confirm box.
  //
  // The element that asks may also carry data-keel-confirm-danger, which
  // shows the red accept button in place of the ordinary one, and
  // data-keel-confirm-accept="…", which is that button's label for this
  // question. Cancel is the first button, so the browser gives it the focus.

  class KeelConfirm extends HTMLElement {
    connectedCallback() {
      var self = this;
      this.dialog = this.querySelector('dialog');
      this.text = this.querySelector('[data-keel-confirm-text]');
      if (!this.dialog || !this.text || this.keelReady) {
        return;
      }
      this.keelReady = true;
      // The accept buttons, each with the label the server gave it.
      this.accepts = list(this.querySelectorAll('[data-keel-accept]')).map(function (button) {
        return { button: button, label: button.textContent };
      });
      this.pending = null;
      this.confirmed = new WeakSet();

      this.dialog.addEventListener('click', function (event) {
        if (justOpened(self.dialog, event)) {
          return;
        }
        if (closest(event.target, '[data-keel-accept]')) {
          self.finish(true);
        } else if (closest(event.target, '[data-keel-cancel]')) {
          self.finish(false);
        }
      });
      // Escape and the backdrop close the dialog without a button: that is
      // a "no". A close this element caused itself has been answered
      // already; its event arrives a moment later and must not cancel a
      // question asked in between.
      this.dialog.addEventListener('close', function () {
        if (self.closedHere) {
          self.closedHere = false;
          return;
        }
        self.finish(false);
      });

      this.onHtmx = function (event) {
        var detail = event.detail;
        if (!detail || typeof detail.issueRequest !== 'function' || !detail.ctx) {
          return;
        }
        event.preventDefault();
        self.ask(String(detail.ctx.confirm), detail.ctx.sourceElement || event.target, function (yes) {
          if (yes) {
            detail.issueRequest();
          } else {
            detail.dropRequest();
          }
        });
      };
      this.onSubmit = function (event) {
        var form = event.target;
        if (!(form instanceof HTMLFormElement) || !form.hasAttribute('data-keel-confirm')) {
          return;
        }
        if (self.confirmed.has(form)) {
          return;
        }
        // Nothing else may see this submit: htmx would send the form now,
        // before the question is answered.
        event.preventDefault();
        event.stopPropagation();
        var submitter = event.submitter;
        self.ask(form.getAttribute('data-keel-confirm'), form, function (yes) {
          if (!yes || !form.isConnected) {
            return;
          }
          // The answer covers exactly one submit. The button that was
          // pressed is passed on if it is still part of the form.
          var button = submitter && submitter.isConnected && submitter.form === form ? submitter : undefined;
          self.confirmed.add(form);
          try {
            form.requestSubmit(button);
          } finally {
            self.confirmed.delete(form);
          }
        });
      };
      document.addEventListener('htmx:confirm', this.onHtmx);
      document.addEventListener('submit', this.onSubmit, true);
    }

    disconnectedCallback() {
      document.removeEventListener('htmx:confirm', this.onHtmx);
      document.removeEventListener('submit', this.onSubmit, true);
      this.keelReady = false;
    }

    // ask shows the question. source is the element that asks; it decides
    // which accept button shows and what it says.
    ask(question, source, done) {
      this.finish(false);
      this.pending = done;
      this.text.textContent = question;
      var asks = source instanceof Element ? source : null;
      var danger = !!asks && asks.hasAttribute('data-keel-confirm-danger');
      var label = asks ? asks.getAttribute('data-keel-confirm-accept') : null;
      // With only one accept button in the page, it is always the one shown.
      var only = this.accepts.length === 1;
      this.accepts.forEach(function (accept) {
        accept.button.hidden = !only && accept.button.hasAttribute('data-keel-danger') !== danger;
        accept.button.textContent = label || accept.label;
      });
      openDialog(this.dialog);
    }

    finish(yes) {
      var done = this.pending;
      this.pending = null;
      if (this.dialog.open) {
        this.closedHere = true;
        this.dialog.close();
      }
      if (done) {
        done(yes);
      }
    }
  }

  // ---- Menu --------------------------------------------------------------
  //
  //   <keel-menu [data-align="end"]>
  //     <button popovertarget="ID" aria-expanded="false">…</button>
  //     <div id="ID" popover role="menu"> <a role="menuitem">…</a> … </div>
  //   </keel-menu>
  //
  // The browser opens and closes the list (popovertarget), also without this
  // file. This element places the list under its button, keeps it on screen,
  // and adds the arrow keys.

  class KeelMenu extends HTMLElement {
    connectedCallback() {
      var self = this;
      this.button = this.querySelector('[popovertarget]');
      this.menu = this.querySelector('[popover]');
      if (!this.button || !this.menu || this.keelReady) {
        return;
      }
      this.keelReady = true;
      this.onMove = function () { self.place(); };

      this.menu.addEventListener('beforetoggle', function (event) {
        if (event.newState === 'open') {
          // The closed popover has no dimensions. Measure it after opening,
          // before the first paint, even if the toggle event arrives later.
          window.requestAnimationFrame(function () {
            if (self.menu.matches(':popover-open')) {
              self.place();
            }
          });
        }
      });
      this.menu.addEventListener('toggle', function (event) {
        var open = event.newState === 'open';
        self.button.setAttribute('aria-expanded', String(open));
        if (open) {
          self.place();
          window.addEventListener('resize', self.onMove);
          window.addEventListener('scroll', self.onMove, true);
          var first = self.items()[0];
          if (first) {
            first.focus();
          }
        } else {
          self.stopFollowing();
        }
      });
      this.menu.addEventListener('keydown', function (event) {
        var items = self.items();
        var at = items.indexOf(document.activeElement);
        var next = -1;
        if (event.key === 'ArrowDown') {
          next = at < items.length - 1 ? at + 1 : 0;
        } else if (event.key === 'ArrowUp') {
          next = at > 0 ? at - 1 : items.length - 1;
        } else if (event.key === 'Home') {
          next = 0;
        } else if (event.key === 'End') {
          next = items.length - 1;
        }
        if (next >= 0 && items[next]) {
          event.preventDefault();
          items[next].focus();
        }
      });
      this.menu.addEventListener('click', function (event) {
        if (closest(event.target, '[role="menuitem"]')) {
          self.close();
        }
      });
      this.menu.addEventListener('focusout', function (event) {
        var to = event.relatedTarget;
        if (to instanceof Node && !self.contains(to)) {
          self.close();
        }
      });
      this.button.addEventListener('keydown', function (event) {
        if (event.key === 'ArrowDown' && !self.menu.matches(':popover-open')) {
          event.preventDefault();
          self.menu.showPopover();
        }
      });
    }

    disconnectedCallback() {
      this.stopFollowing();
      this.keelReady = false;
    }

    stopFollowing() {
      window.removeEventListener('resize', this.onMove);
      window.removeEventListener('scroll', this.onMove, true);
    }

    items() {
      return list(this.menu.querySelectorAll('[role="menuitem"]:not([disabled])'));
    }

    close() {
      if (this.menu.matches(':popover-open')) {
        this.menu.hidePopover();
      }
    }

    // place puts the list just under the button, or above it when there is
    // no room below, and keeps it inside the window. It sets style
    // properties, not a style attribute, which the Content Security Policy
    // allows.
    place() {
      var gap = 6;
      var edge = 8;
      var button = this.button.getBoundingClientRect();
      var style = this.menu.style;
      style.position = 'fixed';
      style.inset = 'auto auto auto 0';
      style.margin = '0';
      var viewport = document.documentElement.getBoundingClientRect().width;
      var atEnd = this.getAttribute('data-align') === 'end';
      var width = this.menu.offsetWidth;
      var height = this.menu.offsetHeight;
      var top = button.bottom + gap;
      var left = atEnd ? button.right - width : button.left;
      left = Math.max(edge, Math.min(left, viewport - width - edge));
      if (top + height > window.innerHeight - edge && button.top - gap - height >= edge) {
        top = button.top - gap - height;
      }
      // Grow from the button's centre, even when a viewport edge shifts the list.
      var origin = Math.max(0, Math.min(width, button.left + button.width / 2 - left));
      style.transformOrigin = Math.round(origin) + 'px ' + (top < button.top ? 'bottom' : 'top');
      style.left = Math.round(left) + 'px';
      style.top = Math.round(top) + 'px';
    }
  }

  // ---- Tabs --------------------------------------------------------------
  //
  //   <keel-tabs>
  //     <nav data-keel-tablist> <a href="#P1" data-keel-tab>…</a> … </nav>
  //     <section id="P1" data-keel-panel> <h3 data-keel-panel-title>…</h3> … </section>
  //   </keel-tabs>
  //
  // Without this file the links jump to the sections, which all show. With
  // it, one section shows at a time and the links become ARIA tabs.

  class KeelTabs extends HTMLElement {
    connectedCallback() {
      var self = this;
      var tablist = this.querySelector('[data-keel-tablist]');
      if (!tablist || this.keelReady) {
        return;
      }
      this.tabs = [];
      this.panels = [];
      list(tablist.querySelectorAll('[data-keel-tab]')).forEach(function (tab) {
        var id = (tab.getAttribute('href') || '').replace(/^#/, '');
        var panel = id ? document.getElementById(id) : null;
        if (panel && self.contains(panel)) {
          self.tabs.push(tab);
          self.panels.push(panel);
        }
      });
      if (!this.tabs.length) {
        return;
      }
      this.keelReady = true;

      tablist.setAttribute('role', 'tablist');
      this.tabs.forEach(function (tab, i) {
        var panel = self.panels[i];
        if (!tab.id) {
          tab.id = panel.id + '-tab';
        }
        tab.setAttribute('role', 'tab');
        tab.setAttribute('aria-controls', panel.id);
        panel.setAttribute('role', 'tabpanel');
        panel.setAttribute('aria-labelledby', tab.id);
        panel.setAttribute('tabindex', '0');
        var title = panel.querySelector('[data-keel-panel-title]');
        if (title) {
          title.hidden = true;
        }
      });

      tablist.addEventListener('click', function (event) {
        var tab = closest(event.target, '[data-keel-tab]');
        var at = self.tabs.indexOf(tab);
        if (at >= 0) {
          event.preventDefault();
          self.select(at, false);
        }
      });
      tablist.addEventListener('keydown', function (event) {
        var at = self.tabs.indexOf(document.activeElement);
        if (at < 0) {
          return;
        }
        var last = self.tabs.length - 1;
        var next = -1;
        if (event.key === 'ArrowRight') {
          next = at < last ? at + 1 : 0;
        } else if (event.key === 'ArrowLeft') {
          next = at > 0 ? at - 1 : last;
        } else if (event.key === 'Home') {
          next = 0;
        } else if (event.key === 'End') {
          next = last;
        }
        if (next >= 0) {
          event.preventDefault();
          self.select(next, true);
        }
      });

      var start = 0;
      this.tabs.forEach(function (tab, i) {
        if (tab.getAttribute('href') === window.location.hash) {
          start = i;
        }
      });
      this.select(start, false);
    }

    disconnectedCallback() {
      this.keelReady = false;
    }

    select(index, focus) {
      var self = this;
      this.tabs.forEach(function (tab, i) {
        var on = i === index;
        tab.setAttribute('aria-selected', String(on));
        tab.setAttribute('tabindex', on ? '0' : '-1');
        self.panels[i].hidden = !on;
      });
      if (focus) {
        this.tabs[index].focus();
      }
    }
  }

  // ---- Toasts ------------------------------------------------------------
  //
  //   <keel-toaster>
  //     <template data-kind="success"> <keel-toast …>…</keel-toast> </template>   one per kind
  //     <keel-toast data-kind="success" role="status">
  //       <p data-keel-toast-text>…</p> <button data-keel-dismiss>…</button>
  //     </keel-toast>
  //   </keel-toaster>
  //
  // Toasts the server rendered are already in the region. New ones arrive
  // through the "keel:toast" event, which htmx raises from an HX-Trigger
  // response header: {"keel:toast": {"messages": [{"k": "success", "t": "Saved."}]}}.
  // A toast leaves by itself after a few seconds unless it is an error, or
  // the pointer or the keyboard focus is on it. While a modal is open, toasts
  // are shown inside it (see toastHome).
  //
  // A request that got no answer at all (the connection was lost, or the
  // request timed out) has no server to send a message. The region carries
  // the words for that in data-keel-unreachable, and shows them as an error
  // toast, one at a time.

  class KeelToast extends HTMLElement {
    connectedCallback() {
      var self = this;
      if (!this.keelReady) {
        this.keelReady = true;
        this.addEventListener('click', function (event) {
          if (closest(event.target, '[data-keel-dismiss]')) {
            self.dismiss();
          }
        });
        if (this.getAttribute('data-kind') !== 'error') {
          this.addEventListener('mouseenter', function () { self.hold(); });
          this.addEventListener('focusin', function () { self.hold(); });
          this.addEventListener('mouseleave', function () { self.wait(); });
          this.addEventListener('focusout', function () { self.wait(); });
        }
      }
      // A toast that is moved (into an open modal, or back) starts its
      // wait again.
      if (this.getAttribute('data-kind') !== 'error' && !this.leaving) {
        this.wait();
      }
    }

    disconnectedCallback() {
      this.hold();
    }

    wait() {
      var self = this;
      this.hold();
      this.timer = window.setTimeout(function () { self.dismiss(); }, TOAST_MS);
    }

    hold() {
      window.clearTimeout(this.timer);
    }

    dismiss() {
      var self = this;
      if (this.leaving) {
        return;
      }
      this.leaving = true;
      this.hold();
      this.classList.add('keel-leaving');
      window.setTimeout(function () { self.remove(); }, LEAVE_MS);
    }
  }

  // toastHome returns where toasts belong right now: the toast region, or,
  // while a modal is open, a copy of the region inside the topmost modal.
  // Everything outside an open modal is inert: a toast left in the page
  // could be seen but not clicked, focused or read out.
  function toastHome(toaster) {
    var modals = list(document.querySelectorAll('dialog[open]')).filter(function (dialog) {
      return dialog.matches(':modal');
    });
    if (!modals.length) {
      return toaster;
    }
    var dialog = modals[modals.length - 1];
    var home = list(dialog.children).filter(function (child) {
      return child.hasAttribute('data-keel-toasts');
    })[0];
    if (!home) {
      home = document.createElement('div');
      home.setAttribute('data-keel-toasts', '');
      home.setAttribute('role', 'region');
      home.setAttribute('aria-live', 'polite');
      home.setAttribute('aria-label', toaster.getAttribute('aria-label') || '');
      home.className = toaster.className;
      dialog.appendChild(home);
    }
    return home;
  }

  // settleToasts moves the toasts on show to where they belong now. It runs
  // whenever a modal opens or closes.
  function settleToasts() {
    var toaster = document.querySelector('keel-toaster');
    if (!toaster) {
      return;
    }
    var home = toastHome(toaster);
    var copies = list(document.querySelectorAll('[data-keel-toasts]'));
    [toaster].concat(copies).forEach(function (region) {
      if (region === home) {
        return;
      }
      list(region.children).forEach(function (child) {
        if (child.localName === 'keel-toast') {
          home.appendChild(child);
        }
      });
      if (region !== toaster) {
        region.remove();
      }
    });
  }

  class KeelToaster extends HTMLElement {
    connectedCallback() {
      var self = this;
      this.onToast = function (event) {
        var messages = event.detail && event.detail.messages;
        if (Array.isArray(messages)) {
          messages.forEach(function (message) { self.show(message); });
        }
      };
      document.addEventListener('keel:toast', this.onToast);

      // htmx raises htmx:error when a request throws. With ctx and no
      // response, it never got an answer. An answer with an error status is
      // a different event and brings its own message from the server; an
      // error thrown after the answer arrived is not the network's.
      this.onLost = function (event) {
        var detail = event.detail;
        var text = self.getAttribute('data-keel-unreachable');
        if (!text || !detail || !detail.ctx || detail.ctx.response) {
          return;
        }
        var showing = list(toastHome(self).children).some(function (child) {
          return child.hasAttribute('data-keel-lost');
        });
        if (!showing) {
          var toast = self.show({ k: 'error', t: text });
          if (toast) {
            toast.setAttribute('data-keel-lost', '');
          }
        }
      };
      document.addEventListener('htmx:error', this.onLost);

      // Messages that were in the page when it loaded are put into the
      // region again once the page has loaded. A screen reader announces
      // what is added to a live region, not what was already in it.
      if (!this.keelAnnounced) {
        this.keelAnnounced = true;
        var again = function () {
          window.setTimeout(function () {
            list(self.children).forEach(function (child) {
              if (child.localName === 'keel-toast') {
                toastHome(self).appendChild(child);
              }
            });
          }, 250);
        };
        if (document.readyState === 'complete') {
          again();
        } else {
          window.addEventListener('load', again, { once: true });
        }
      }
    }

    disconnectedCallback() {
      document.removeEventListener('keel:toast', this.onToast);
      document.removeEventListener('htmx:error', this.onLost);
    }

    // show adds a toast and returns it, or null if there was nothing to
    // show.
    show(message) {
      if (!message || typeof message.t !== 'string' || !message.t) {
        return null;
      }
      var kinds = ['notice', 'success', 'warning', 'error'];
      var kind = kinds.indexOf(message.k) >= 0 ? message.k : 'notice';
      var template = this.querySelector('template[data-kind="' + kind + '"]');
      var source = template && template.content.firstElementChild;
      if (!source) {
        return null;
      }
      var toast = source.cloneNode(true);
      var text = toast.querySelector('[data-keel-toast-text]');
      if (text) {
        // Text, never markup: a message cannot inject HTML.
        text.textContent = message.t;
      }
      var home = toastHome(this);
      home.appendChild(toast);
      var shown = list(home.children).filter(function (child) {
        return child.localName === 'keel-toast';
      });
      while (shown.length > MAX_TOASTS) {
        shown.shift().remove();
      }
      return toast;
    }
  }

  // ---- Theme switch ------------------------------------------------------
  //
  //   <keel-theme hidden>
  //     <button data-keel-theme-value="system" aria-pressed="false">…</button>
  //     <button data-keel-theme-value="light" …> <button data-keel-theme-value="dark" …>
  //   </keel-theme>
  //
  // It is rendered hidden, because it does nothing without this file. The
  // choice is kept in this browser (theme.js applies it before the page is
  // painted); "system" forgets it.

  function storedTheme() {
    try {
      var theme = localStorage.getItem(THEME_KEY);
      return theme === 'light' || theme === 'dark' ? theme : 'system';
    } catch (e) {
      return 'system';
    }
  }

  function applyTheme(theme) {
    try {
      if (theme === 'light' || theme === 'dark') {
        localStorage.setItem(THEME_KEY, theme);
      } else {
        localStorage.removeItem(THEME_KEY);
      }
    } catch (e) {
      // Storage is blocked: the choice lasts for this page only.
    }
    if (theme === 'light' || theme === 'dark') {
      document.documentElement.setAttribute('data-theme', theme);
    } else {
      document.documentElement.removeAttribute('data-theme');
    }
    list(document.querySelectorAll('keel-theme')).forEach(function (el) {
      if (typeof el.sync === 'function') {
        el.sync(theme);
      }
    });
  }

  class KeelTheme extends HTMLElement {
    connectedCallback() {
      var self = this;
      if (!this.keelReady) {
        this.keelReady = true;
        this.addEventListener('click', function (event) {
          var button = closest(event.target, '[data-keel-theme-value]');
          if (button && self.contains(button)) {
            applyTheme(button.getAttribute('data-keel-theme-value'));
          }
        });
      }
      this.hidden = false;
      var current = document.documentElement.getAttribute('data-theme');
      this.sync(current === 'light' || current === 'dark' ? current : storedTheme());
    }

    sync(theme) {
      list(this.querySelectorAll('[data-keel-theme-value]')).forEach(function (button) {
        button.setAttribute('aria-pressed', String(button.getAttribute('data-keel-theme-value') === theme));
      });
    }
  }

  customElements.define('keel-modal', KeelModal);
  customElements.define('keel-confirm', KeelConfirm);
  customElements.define('keel-menu', KeelMenu);
  customElements.define('keel-tabs', KeelTabs);
  customElements.define('keel-toast', KeelToast);
  customElements.define('keel-toaster', KeelToaster);
  customElements.define('keel-theme', KeelTheme);
})();
