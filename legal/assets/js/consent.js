/*
 * Keel's cookie consent banner: <keel-consent>.
 *
 * The server renders everything a visitor sees, hidden: the text, the three
 * answers and one checkbox for each optional category. This script shows
 * the banner to a visitor who has not answered the current question,
 * records the answer in one first-party cookie, and tells the page with the
 * keel:consent event. It holds no HTML, no wording and no settings of its
 * own, so it works under a strict Content Security Policy.
 *
 * It never loads anything. The site leaves optional scripts out of the page
 * until the cookie allows them, or loads them itself when the event fires.
 *
 * For other scripts the element offers:
 *   el.allowed('analytics')   is this category allowed right now?
 *   el.open()                 show the banner again, to change the answer
 *   the keel:consent event    detail {decided: true, allowed: ['analytics']}
 *
 * Written rules, enforced by a test: no eval, no HTML from strings, no
 * browser storage, no new elements. The cookie is read in readCookie and
 * written in writeCookie and nowhere else. One request is made, in keep(),
 * to the address the server rendered.
 */
'use strict';
(() => {
  if (!window.customElements) return;

  const DAY = 86400;
  // The longest cookie value that is looked at.
  const MAX_VALUE = 512;
  // What a category's key, a version and a cookie's name look like. The
  // server checks the same things; a value that does not fit is not used.
  const KEY = /^[a-z][a-z0-9_]{0,31}$/;
  const VERSION = /^[0-9a-f]{1,32}$/;
  const NAME = /^[A-Za-z0-9_-]{1,64}$/;
  const SECONDS = /^[0-9]{1,12}$/;

  // readCookie is the only place this script reads cookies.
  function readCookie(name) {
    const all = document.cookie;
    const pairs = all ? all.split('; ') : [];
    for (const pair of pairs) {
      const at = pair.indexOf('=');
      if (at > 0 && pair.slice(0, at) === name) return pair.slice(at + 1);
    }
    return '';
  }

  // writeCookie is the only place this script writes one. The cookie
  // belongs to this host alone, is sent only with requests to it, and is
  // HTTPS-only wherever the site is.
  function writeCookie(name, value, maxAge, secure) {
    document.cookie = name + '=' + value + '; Max-Age=' + maxAge + '; Path=/; SameSite=Lax' + (secure ? '; Secure' : '');
  }

  // local reports whether an address is a path on this site.
  function local(address) {
    return address.charAt(0) === '/' && address.charAt(1) !== '/' && address.charAt(1) !== '\\';
  }

  class KeelConsent extends HTMLElement {
    connectedCallback() {
      this.banner = this.querySelector('[data-banner]');
      if (!this.banner) return;
      if (!this.wired) {
        this.wired = true;
        this.opener = null;
        this.addEventListener('click', (e) => this.onClick(e));
        this.addEventListener('keydown', (e) => this.onKey(e));
        this.onOpener = (e) => {
          const opener = e.target instanceof Element ? e.target.closest('[data-keel-consent-open]') : null;
          if (opener) {
            e.preventDefault();
            this.show(opener);
          }
        };
      }
      document.addEventListener('click', this.onOpener);
      // The controls that reopen the banner are useless without this
      // script, so the server renders them hidden.
      for (const opener of document.querySelectorAll('[data-keel-consent-open]')) opener.hidden = false;
      this.apply(this.read());
      if (!this.state.decided) this.show(null);
    }

    disconnectedCallback() {
      if (this.onOpener) document.removeEventListener('click', this.onOpener);
    }

    get boxes() {
      return Array.from(this.querySelectorAll('input[data-category]')).filter((box) => KEY.test(box.value));
    }

    // keys are the categories the site asks about.
    get keys() {
      return this.boxes.map((box) => box.value);
    }

    get maxAge() {
      const n = parseInt(this.getAttribute('max-age'), 10);
      return n > 0 ? n : 180 * DAY;
    }

    get cookieName() {
      const name = this.getAttribute('cookie') || '';
      return NAME.test(name) ? name : 'keel_consent';
    }

    // read returns the answer the cookie holds. Anything but a well-formed
    // answer to this version of the question, given within its lifetime,
    // is no answer.
    read() {
      const none = { decided: false, allowed: [] };
      const raw = readCookie(this.cookieName);
      if (!raw || raw.length > MAX_VALUE) return none;
      const parts = raw.split(':');
      if (parts.length !== 3 || parts[0] !== this.getAttribute('version')) return none;
      if (!SECONDS.test(parts[1])) return none;
      const at = parseInt(parts[1], 10);
      const now = Math.floor(Date.now() / 1000);
      if (at > now + DAY || now - at > this.maxAge) return none;
      const known = this.keys;
      const allowed = [];
      if (parts[2] !== '') {
        for (const key of parts[2].split('.')) {
          if (!KEY.test(key)) return none;
          if (known.indexOf(key) >= 0 && allowed.indexOf(key) < 0) allowed.push(key);
        }
      }
      allowed.sort();
      return { decided: true, allowed };
    }

    // decide records an answer: the categories in keys are allowed and
    // every other one is refused.
    decide(keys) {
      const version = this.getAttribute('version') || '';
      if (!VERSION.test(version)) return;
      const known = this.keys;
      const allowed = keys.filter((key, i) => known.indexOf(key) >= 0 && keys.indexOf(key) === i).sort();
      const before = this.state.allowed.join('.');
      const value = version + ':' + Math.floor(Date.now() / 1000) + ':' + allowed.join('.');
      writeCookie(this.cookieName, value, this.maxAge, this.hasAttribute('secure'));
      const kept = this.keep();
      this.apply({ decided: true, allowed });
      this.hide();
      const status = this.querySelector('[data-status]');
      if (status) status.textContent = status.getAttribute('data-saved') || '';
      this.dispatchEvent(new CustomEvent('keel:consent', { bubbles: true, detail: { decided: true, allowed: allowed.slice() } }));
      // The server decides what is in the page. When it should now be
      // something else, and the site asked for it, load the page again.
      if (this.hasAttribute('reload') && before !== allowed.join('.')) {
        kept.then(() => location.reload());
      }
    }

    // keep asks the site to set the cookie again itself. Some browsers
    // keep a cookie written by a script for a week at most; one the site
    // sets lasts its whole life. The request carries nothing but the
    // cookie. If it fails, the answer still stands.
    keep() {
      const endpoint = this.getAttribute('endpoint') || '';
      if (!local(endpoint)) return Promise.resolve();
      return fetch(endpoint, { method: 'POST', credentials: 'same-origin', cache: 'no-store', keepalive: true }).then(
        () => undefined,
        () => undefined,
      );
    }

    // apply makes an answer the current one and shows it on the element,
    // for styles and for other scripts.
    apply(state) {
      this.state = state;
      this.toggleAttribute('data-decided', state.decided);
      this.setAttribute('data-allowed', state.allowed.join(' '));
    }

    // allowed reports whether a category is allowed right now.
    allowed(key) {
      return key === 'necessary' || this.state.allowed.indexOf(key) >= 0;
    }

    // open shows the banner again, so the visitor can change their answer.
    open() {
      this.show(document.activeElement instanceof HTMLElement && document.activeElement !== document.body ? document.activeElement : this);
    }

    // show reveals the banner. opener is the control that asked for it, or
    // null when the banner shows by itself because nothing was answered
    // yet. It moves focus only when the visitor asked.
    show(opener) {
      this.opener = opener;
      for (const box of this.boxes) box.checked = this.state.allowed.indexOf(box.value) >= 0;
      // Someone changing an answer wants the choices; someone seeing the
      // question for the first time gets the short form.
      this.expand(this.state.decided);
      const close = this.querySelector('[data-action="close"]');
      if (close) close.hidden = !this.state.decided;
      this.banner.hidden = false;
      const title = this.banner.querySelector('h2');
      if (opener && title) title.focus();
    }

    // hide puts the banner away and gives focus back to whatever opened it.
    hide() {
      this.banner.hidden = true;
      const opener = this.opener;
      this.opener = null;
      if (opener && opener !== this && opener.isConnected) opener.focus();
    }

    // expand shows or hides the list of categories.
    expand(on) {
      const choices = this.querySelector('[data-choices]');
      if (choices) choices.hidden = !on;
      const toggle = this.querySelector('[data-action="choose"]');
      if (toggle) toggle.setAttribute('aria-expanded', on ? 'true' : 'false');
    }

    onClick(e) {
      const button = e.target instanceof Element ? e.target.closest('[data-action]') : null;
      if (!button || !this.contains(button)) return;
      switch (button.getAttribute('data-action')) {
        case 'necessary':
          this.decide([]);
          break;
        case 'all':
          this.decide(this.keys);
          break;
        case 'save':
          this.decide(this.boxes.filter((box) => box.checked).map((box) => box.value));
          break;
        case 'choose':
          this.expand(button.getAttribute('aria-expanded') !== 'true');
          break;
        case 'close':
          if (this.state.decided) this.hide();
          break;
        default:
      }
    }

    // Escape puts the banner away once there is an answer to fall back on.
    // Before that it stays: closing it would not be an answer.
    onKey(e) {
      if (e.key === 'Escape' && this.state.decided && !this.banner.hidden) {
        e.stopPropagation();
        this.hide();
      }
    }
  }

  customElements.define('keel-consent', KeelConsent);
})();
