/*
 * The copy button's self-test. It runs in a real browser, started by
 * TestCopyButtonInARealBrowser, on a page that shows a new token under the
 * site's real Content Security Policy, and posts what it found to the test.
 *
 * This file is test code. The written rules for Keel's scripts do not apply
 * to it.
 */
'use strict';
(async () => {
  const results = [];
  const check = (name, ok, detail) => results.push({ name, ok: !!ok, detail: ok ? '' : String(detail === undefined ? '' : detail) });
  const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
  const until = async (fn, ms = 5000) => {
    const end = Date.now() + ms;
    for (;;) {
      const v = fn();
      if (v) return v;
      if (Date.now() > end) return null;
      await sleep(20);
    }
  };
  const violations = [];
  document.addEventListener('securitypolicyviolation', (e) => violations.push(e.violatedDirective + ' ' + e.blockedURI));

  try {
    const root = document.querySelector('keel-copy');
    const field = root && root.querySelector('[data-copy-field]');
    const button = root && root.querySelector('[data-copy-button]');
    const status = root && root.querySelector('[data-copy-status]');
    check('the page has the copy element, its field and its button', root && field && button && status);

    check('the script defined the element', await until(() => window.customElements.get('keel-copy')));
    check('the button is shown once the script runs', await until(() => !button.hidden && getComputedStyle(button).display !== 'none'),
      'hidden=' + button.hidden + ' display=' + getComputedStyle(button).display);
    check('the button says Copy', button.textContent.trim() === 'Copy', button.textContent);

    const expect = document.getElementById('expect');
    const token = expect.getAttribute('data-a') + expect.getAttribute('data-b');
    check('the field holds the token', field.value === token && token.length === 48, field.value.length);
    check('the field cannot be edited', field.readOnly);
    check('the token is nowhere else in the page', document.documentElement.outerHTML.split(token).length === 2,
      document.documentElement.outerHTML.split(token).length - 1);

    // A headless browser can load the script before the window has focus.
    // Wait for activation so the field receives the focus event synchronously.
    check('the page has focus', await until(() => document.hasFocus()));
    field.blur();
    field.focus();
    check('focusing the field selects all of it', field.selectionStart === 0 && field.selectionEnd === token.length,
      field.selectionStart + '..' + field.selectionEnd);

    const copied = button.getAttribute('data-copied');
    const manual = button.getAttribute('data-manual');
    button.click();
    const said = await until(() => {
      const text = button.textContent.trim();
      return text === copied || text === manual ? text : null;
    });
    check('a click says what happened', said, button.textContent);
    check('screen readers are told too', status.textContent === said, status.textContent);
    if (said === manual) {
      check('when the browser will not copy, the token is left selected', document.activeElement === field && field.selectionEnd === token.length);
    } else {
      // Read it back where the browser allows; a headless browser may not.
      let read = null;
      try {
        read = await navigator.clipboard.readText();
      } catch (err) {
        read = null;
      }
      check('the clipboard holds the token', read === null || read === token, read);
    }
    check('the button goes back to Copy', await until(() => button.textContent.trim() === 'Copy', 4000), button.textContent);
    check('the field still holds the token', field.value === token);
    check('nothing broke the content security policy', violations.length === 0, violations.join('; '));
  } catch (err) {
    check('the self-test ran to the end', false, err && err.stack ? err.stack : err);
  }
  await fetch('/test/report', { method: 'POST', body: JSON.stringify(results) });
})();
