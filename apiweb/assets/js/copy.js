/*
 * <keel-copy>: a button that copies the value of a field.
 *
 *   <keel-copy>
 *     <input data-copy-field readonly value="...">
 *     <button type="button" hidden data-copy-button
 *             data-copied="Copied" data-manual="Press Ctrl+C or Cmd+C">Copy</button>
 *     <span data-copy-status role="status"></span>
 *   </keel-copy>
 *
 * The server renders everything, with the button hidden. This script shows
 * the button, so a page without scripts has no button that does nothing; the
 * field is still there to copy by hand. A click on the field selects all of
 * it.
 *
 * The script sends nothing anywhere and keeps nothing: the value goes from
 * the field to the clipboard and that is all.
 */
(function () {
  'use strict';

  if (!window.customElements || window.customElements.get('keel-copy')) {
    return;
  }

  class KeelCopy extends HTMLElement {
    connectedCallback() {
      if (this.wired) {
        return;
      }
      const field = this.querySelector('[data-copy-field]');
      const button = this.querySelector('[data-copy-button]');
      const status = this.querySelector('[data-copy-status]');
      if (!field || !button) {
        return;
      }
      this.wired = true;
      const label = button.textContent;
      let timer = 0;

      // say shows text on the button for a moment and tells screen readers.
      const say = (text) => {
        button.textContent = text;
        if (status) {
          status.textContent = text;
        }
        window.clearTimeout(timer);
        timer = window.setTimeout(() => {
          button.textContent = label;
        }, 2000);
      };
      const copied = () => say(button.getAttribute('data-copied') || label);

      // byHand selects the field and asks the browser to copy the
      // selection. Where that is not allowed either, the field stays
      // selected and the visitor is told which keys to press.
      const byHand = () => {
        field.focus();
        field.select();
        let ok = false;
        try {
          ok = document.execCommand('copy');
        } catch (err) {
          ok = false;
        }
        if (ok) {
          copied();
        } else {
          say(button.getAttribute('data-manual') || label);
        }
      };

      field.addEventListener('focus', () => field.select());
      button.addEventListener('click', () => {
        if (window.isSecureContext && navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(field.value).then(copied, byHand);
        } else {
          byHand();
        }
      });
      button.hidden = false;
    }
  }

  window.customElements.define('keel-copy', KeelCopy);
})();
