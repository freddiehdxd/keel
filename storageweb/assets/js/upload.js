/*
 * Keel's upload dropzone: <keel-upload>.
 *
 * The server renders everything a visitor sees: the drop area, the file
 * input, and a <template> for one file's row. This script only copies that
 * template and fills in text, so it works under a strict Content Security
 * Policy and holds no HTML and no wording of its own.
 *
 * A file is sent in parts, straight to the storage service, through signed
 * links the site hands out one at a time. The site decides everything that
 * matters (the type, the size, which parts arrived); what is checked here is
 * only a courtesy so that an obviously wrong file is refused at once.
 *
 * Written rules, enforced by a test: no eval, no HTML from strings, no
 * browser storage, no cookies. Network requests are made in exactly two
 * places: api(), to the endpoint the server rendered, and put(), to a link
 * that endpoint returned.
 */
'use strict';
(() => {
  // How much of a file the site looks at to work out its type.
  const HEAD_BYTES = 4096;
  // How much of each end of a file identifies it for resuming.
  const EDGE_BYTES = 65536;
  const PARTS_AT_ONCE = 3;
  const FILES_AT_ONCE = 2;
  // How many times one part is tried before the file's upload stops.
  const TRIES = 3;
  const IMAGE_TYPES = ['image/jpeg', 'image/png', 'image/gif', 'image/webp'];

  // problem makes an error that says what kind of failure it was:
  //   network  the request never got an answer
  //   server   the site or the storage service failed; trying again may work
  //   link     a signed link was refused; a fresh one may work
  //   refused  the site turned the file down; trying again will not help
  //   gone     the upload no longer exists
  //   aborted  the visitor paused or removed the file
  function problem(kind, message, status) {
    const err = new Error(message || kind);
    err.kind = kind;
    err.shown = message || '';
    err.status = status || 0;
    return err;
  }

  // api is the only place this script talks to the site.
  async function api(method, url, body) {
    let res;
    try {
      res = await fetch(url, {
        method,
        credentials: 'same-origin',
        cache: 'no-store',
        headers: body ? { 'Content-Type': 'application/json' } : {},
        body: body ? JSON.stringify(body) : undefined,
      });
    } catch (_) {
      throw problem('network');
    }
    if (res.status === 204) return null;
    let data = null;
    try {
      data = await res.json();
    } catch (_) {
      data = null;
    }
    if (res.ok && data) return data;
    const shown = data && data.error ? data.error.message : '';
    if (res.status === 422) throw problem('refused', shown, res.status);
    if (res.status >= 500 || res.status === 429 || res.ok) throw problem('server', shown, res.status);
    throw problem('gone', shown, res.status);
  }

  // put is the only place this script sends a file's bytes: one part, to a
  // signed link. The browser states the part's length itself, and the link
  // only accepts that length.
  function put(link, blob, onProgress, track) {
    return new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      xhr.open('PUT', link);
      xhr.upload.onprogress = (e) => onProgress(e.loaded);
      xhr.onload = () => {
        if (xhr.status >= 200 && xhr.status < 300) resolve();
        else reject(problem(xhr.status >= 500 ? 'server' : 'link', '', xhr.status));
      };
      xhr.onerror = () => reject(problem('network'));
      xhr.onabort = () => reject(problem('aborted'));
      track(xhr);
      xhr.send(blob);
    });
  }

  const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

  // fill puts values into a server-rendered sentence: "{done} of {total}".
  function fill(text, values) {
    return (text || '').replace(/\{(\w+)\}/g, (whole, key) => (key in values ? values[key] : whole));
  }

  function sizeText(n) {
    const units = ['bytes', 'KB', 'MB', 'GB', 'TB'];
    let u = 0;
    while (n >= 1024 && u < units.length - 1) {
      n /= 1024;
      u++;
    }
    return (u === 0 || n >= 100 ? Math.round(n) : n.toFixed(1)) + ' ' + units[u];
  }

  function toBase64(bytes) {
    let s = '';
    for (let i = 0; i < bytes.length; i++) s += String.fromCharCode(bytes[i]);
    return btoa(s);
  }

  // fingerprint identifies a file by its two ends, so the site can find an
  // interrupted upload of the same file again. Where the browser cannot
  // hash (a page not served securely) there is simply no resuming.
  async function fingerprint(file) {
    if (!(window.crypto && window.crypto.subtle)) return '';
    const first = new Uint8Array(await file.slice(0, EDGE_BYTES).arrayBuffer());
    const last = file.size > EDGE_BYTES
      ? new Uint8Array(await file.slice(Math.max(EDGE_BYTES, file.size - EDGE_BYTES)).arrayBuffer())
      : new Uint8Array(0);
    const both = new Uint8Array(first.length + last.length);
    both.set(first);
    both.set(last, first.length);
    const sum = new Uint8Array(await window.crypto.subtle.digest('SHA-256', both));
    let hex = '';
    for (let i = 0; i < sum.length; i++) hex += sum[i].toString(16).padStart(2, '0');
    return hex;
  }

  class KeelUpload extends HTMLElement {
    connectedCallback() {
      this.onOnline = () => {
        this.items.filter((item) => item.state === 'offline').forEach((item) => this.retry(item));
      };
      window.addEventListener('online', this.onOnline);
      if (this.items) return;
      this.items = [];
      this.input = this.querySelector('[data-input]');
      this.list = this.querySelector('[data-list]');
      this.status = this.querySelector('[data-status]');
      this.template = this.querySelector('template[data-row]');
      if (!this.input || !this.list || !this.template) return;

      this.input.addEventListener('change', () => {
        this.add(Array.from(this.input.files || []));
        this.input.value = '';
      });
      const dragging = (e) => e.dataTransfer && Array.from(e.dataTransfer.types || []).includes('Files');
      this.addEventListener('dragover', (e) => {
        if (!dragging(e)) return;
        e.preventDefault();
        this.setAttribute('data-over', '');
      });
      this.addEventListener('dragleave', (e) => {
        if (!this.contains(e.relatedTarget)) this.removeAttribute('data-over');
      });
      this.addEventListener('drop', (e) => {
        if (!dragging(e)) return;
        e.preventDefault();
        this.removeAttribute('data-over');
        this.add(Array.from(e.dataTransfer.files || []));
      });
      this.list.addEventListener('click', (e) => {
        const button = e.target.closest('button[data-action]');
        if (!button) return;
        const item = this.items.find((i) => i.row.contains(button));
        const action = { pause: this.pause, resume: this.resume, retry: this.retry, remove: this.remove }[button.dataset.action];
        if (item && action) action.call(this, item);
      });
    }

    disconnectedCallback() {
      window.removeEventListener('online', this.onOnline);
    }

    number(name, fallback) {
      const n = parseInt(this.getAttribute(name), 10);
      return Number.isFinite(n) ? n : fallback;
    }

    message(key) {
      return this.getAttribute('data-msg-' + key) || '';
    }

    say(key, item) {
      if (this.status) this.status.textContent = fill(this.getAttribute('data-say-' + key), { name: item.file.name });
    }

    endpoint() {
      return this.getAttribute('endpoint') || '/uploads';
    }

    // add takes files the visitor picked or dropped.
    add(files) {
      const most = this.number('max-files', 1);
      if (most === 1 && files.length > 0) {
        // A single-file dropzone holds the latest choice.
        this.items.slice().forEach((item) => this.remove(item, true));
      }
      for (const file of files) {
        const item = this.makeRow(file);
        const reason = this.refusal(file, most);
        if (reason) {
          item.state = 'refused';
          item.shown = this.message(reason);
        }
        this.show(item);
      }
      this.pump();
    }

    // refusal is the courtesy check before anything is sent. The site makes
    // the real decisions; this only spares the visitor a wait.
    refusal(file, most) {
      const held = this.items.filter((item) => item.state !== 'refused').length;
      if (held > most) return 'too_many';
      if (file.size === 0) return 'empty';
      if (file.size > this.number('max-size', Infinity)) return 'too_large';
      const types = (this.getAttribute('data-types') || '').split(' ');
      const extensions = (this.getAttribute('data-extensions') || '').split(' ');
      const dot = file.name.lastIndexOf('.');
      const extension = dot >= 0 ? file.name.slice(dot).toLowerCase() : '';
      // Only a file whose stated type and name both say "wrong" is turned
      // away here. Anything unclear is left for the site to judge from the
      // file's own bytes.
      if (file.type && !types.includes(file.type) && !extensions.includes(extension)) return 'type';
      return '';
    }

    makeRow(file) {
      const row = this.template.content.firstElementChild.cloneNode(true);
      const item = {
        file, row, state: 'queued', shown: '', id: '', partSize: 0, parts: 0,
        done: new Set(), sent: new Map(), requests: new Set(),
        running: false, stop: false, removed: false, announced: false, preview: '',
      };
      row.querySelector('[data-name]').textContent = file.name;
      row.querySelectorAll('button[data-action]').forEach((button) => {
        const label = button.textContent.trim();
        button.setAttribute('aria-label', label + ': ' + file.name);
        button.setAttribute('title', label);
      });
      this.preview(item);
      this.items.push(item);
      this.list.appendChild(row);
      return item;
    }

    // preview shows the picked picture or video itself, from the visitor's
    // own device, before any of it is uploaded.
    preview(item) {
      const type = item.file.type || '';
      const selector = IMAGE_TYPES.includes(type) ? '[data-preview-image]' : type.startsWith('video/') ? '[data-preview-video]' : '';
      const target = selector ? item.row.querySelector(selector) : null;
      if (!target) return;
      const icon = item.row.querySelector('[data-preview-icon]');
      item.preview = URL.createObjectURL(item.file);
      const back = () => {
        target.hidden = true;
        if (icon) icon.hidden = false;
      };
      target.addEventListener('error', back);
      target.src = item.preview;
      target.hidden = false;
      if (icon) icon.hidden = true;
    }

    sentBytes(item) {
      let bytes = 0;
      item.done.forEach((n) => { bytes += this.partLength(item, n); });
      item.sent.forEach((loaded) => { bytes += loaded; });
      return Math.min(bytes, item.file.size);
    }

    partLength(item, n) {
      return Math.min(item.partSize, item.file.size - (n - 1) * item.partSize);
    }

    // show brings a row in line with its item's state.
    show(item) {
      const row = item.row;
      const total = item.file.size;
      const sent = item.state === 'done' ? total : this.sentBytes(item);
      const values = { done: sizeText(sent), total: sizeText(total), name: item.file.name };
      const detail = (item.state === 'refused' || item.state === 'failed') && item.shown
        ? item.shown
        : fill(this.message(item.state), values);
      row.querySelector('[data-detail]').textContent = detail;
      const bar = row.querySelector('[data-progress]');
      bar.value = total > 0 ? Math.floor((sent / total) * 100) : 0;
      bar.hidden = item.state === 'refused' || item.state === 'done';
      const visible = {
        queued: ['remove'], starting: ['pause', 'remove'], uploading: ['pause', 'remove'], paused: ['resume', 'remove'],
        checking: [], done: ['remove'], offline: ['retry', 'remove'], failed: ['retry', 'remove'], refused: ['remove'],
      }[item.state] || [];
      // A button that is pressed often disappears: Pause gives way to
      // Resume. Keyboard focus must not fall out of the row when it does.
      const focused = row.contains(document.activeElement) ? document.activeElement : null;
      row.querySelectorAll('button[data-action]').forEach((button) => {
        button.hidden = !visible.includes(button.dataset.action);
      });
      if (focused && focused.hidden) {
        const next = row.querySelector('button[data-action]:not([hidden])');
        if (next) next.focus();
      }
      row.setAttribute('data-state', item.state);
      row.setAttribute('data-id', item.id);
    }

    setState(item, state) {
      item.state = state;
      this.show(item);
    }

    // pump starts waiting files while there is room.
    pump() {
      let active = this.items.filter((item) => item.running).length;
      for (const item of this.items) {
        if (active >= FILES_AT_ONCE) return;
        if (item.state === 'queued' && !item.running) {
          active++;
          this.run(item);
        }
      }
    }

    async run(item) {
      item.running = true;
      item.stop = false;
      item.shown = '';
      try {
        await this.begin(item);
        await this.sendParts(item);
        await this.finish(item);
      } catch (err) {
        this.settle(item, err);
      } finally {
        item.running = false;
        this.pump();
      }
    }

    // settle shows why an upload stopped.
    settle(item, err) {
      // A run that was stopped on purpose (paused, removed, or paused and
      // resumed again before it had wound down) has nothing to report: the
      // row already shows what the visitor chose.
      if (err.kind === 'aborted' || item.removed || item.state === 'paused') return;
      if (err.kind === 'refused') {
        item.shown = err.shown;
        this.setState(item, 'refused');
      } else if (err.kind === 'network' && navigator.onLine === false) {
        this.setState(item, 'offline');
      } else {
        item.shown = err.kind === 'server' || err.kind === 'gone' ? err.shown : '';
        this.setState(item, 'failed');
      }
      this.say('failed', item);
    }

    halt(item) {
      if (item.stop) throw problem('aborted');
    }

    stopRequests(item) {
      item.stop = true;
      item.requests.forEach((xhr) => xhr.abort());
    }

    // begin tells the site about the file. The site works out the type from
    // the file's first bytes and may turn it down here, before anything is
    // uploaded; for a file it has seen before it answers with the parts it
    // already holds.
    async begin(item) {
      this.setState(item, 'starting');
      const file = item.file;
      const head = toBase64(new Uint8Array(await file.slice(0, HEAD_BYTES).arrayBuffer()));
      let resume = '';
      try {
        resume = await fingerprint(file);
      } catch (_) {
        resume = '';
      }
      this.halt(item);
      const up = await api('POST', this.endpoint(), {
        kind: this.getAttribute('kind') || '', name: file.name, size: file.size, head, resume,
      });
      item.id = up.id;
      item.partSize = up.partSize;
      item.parts = up.parts;
      item.done = new Set(up.done || []);
      item.sent.clear();
      if (!item.announced) {
        item.announced = true;
        this.say('started', item);
      }
      this.halt(item);
    }

    async sendParts(item) {
      this.setState(item, 'uploading');
      const waiting = [];
      for (let n = 1; n <= item.parts; n++) if (!item.done.has(n)) waiting.push(n);
      const worker = async () => {
        while (waiting.length > 0) {
          this.halt(item);
          await this.sendPart(item, waiting.shift());
        }
      };
      const workers = [];
      for (let i = 0; i < Math.min(PARTS_AT_ONCE, waiting.length); i++) workers.push(worker());
      try {
        await Promise.all(workers);
      } catch (err) {
        // One part gave up: stop the others before saying so.
        this.stopRequests(item);
        await Promise.allSettled(workers);
        throw err;
      }
    }

    async sendPart(item, n) {
      const start = (n - 1) * item.partSize;
      const blob = item.file.slice(start, start + this.partLength(item, n));
      const pause = this.number('retry-wait', 1000);
      let last = problem('server');
      for (let attempt = 0; attempt < TRIES; attempt++) {
        if (attempt > 0) await wait(pause * attempt * attempt);
        this.halt(item);
        try {
          // A link is asked for just before it is used, so it cannot go
          // stale while other parts are on their way.
          const res = await api('POST', this.endpoint() + '/' + item.id + '/parts', { numbers: [n] });
          this.halt(item);
          await put(res.links[n], blob, (loaded) => {
            item.sent.set(n, loaded);
            this.show(item);
          }, (xhr) => {
            item.requests.add(xhr);
            xhr.addEventListener('loadend', () => item.requests.delete(xhr));
          });
          item.sent.delete(n);
          item.done.add(n);
          this.show(item);
          return;
        } catch (err) {
          item.sent.delete(n);
          if (err.kind === 'aborted' || err.kind === 'refused' || err.kind === 'gone') throw err;
          last = err;
        }
      }
      throw last;
    }

    // finish asks the site to check the file. The site answers "checking"
    // while it works, "pending" with the parts it is missing if any did not
    // arrive, and finally "ready" or "refused".
    async finish(item) {
      this.setState(item, 'checking');
      const url = this.endpoint() + '/' + item.id;
      const pause = this.number('poll-wait', 1000);
      for (let round = 0; round < 6; round++) {
        let res = await api('POST', url + '/complete');
        for (let asked = 0; res.state === 'checking' && asked < 900; asked++) {
          await wait(pause);
          if (item.removed) throw problem('aborted');
          res = await api('GET', url);
        }
        if (res.state === 'ready') {
          this.setState(item, 'done');
          this.say('done', item);
          this.dispatchEvent(new CustomEvent('keel:uploaded', {
            bubbles: true,
            detail: { id: res.file.id, kind: res.file.kind, name: res.file.name, file: res.file },
          }));
          return;
        }
        if (res.state === 'refused') throw problem('refused', res.message || '');
        if (res.missing && res.missing.length > 0) {
          res.missing.forEach((n) => item.done.delete(n));
          await this.sendParts(item);
          this.setState(item, 'checking');
        } else {
          await wait(pause);
        }
      }
      throw problem('server');
    }

    pause(item) {
      if (item.state !== 'uploading' && item.state !== 'starting') return;
      this.setState(item, 'paused');
      this.stopRequests(item);
    }

    resume(item) {
      if (item.state !== 'paused') return;
      this.restart(item);
    }

    retry(item) {
      if (item.state !== 'failed' && item.state !== 'offline') return;
      this.restart(item);
    }

    // restart queues a file again. If its last run is still winding down,
    // it is queued the moment that ends.
    async restart(item) {
      this.setState(item, 'queued');
      for (let i = 0; item.running && i < 200; i++) await wait(25);
      if (!item.removed && item.state === 'queued') this.pump();
    }

    // remove takes a file out of the list. An unfinished upload is cancelled
    // at the site, which discards what was stored; a finished file stays
    // where it is, and only its row goes.
    remove(item, quiet) {
      if (item.state === 'checking') return;
      item.removed = true;
      this.stopRequests(item);
      if (item.id && item.state !== 'done') {
        api('DELETE', this.endpoint() + '/' + item.id).catch(() => {});
      }
      if (item.preview) URL.revokeObjectURL(item.preview);
      const hadFocus = item.row.contains(document.activeElement);
      item.row.remove();
      this.items = this.items.filter((other) => other !== item);
      if (quiet !== true) this.say('removed', item);
      if (hadFocus) this.input.focus();
      this.pump();
    }
  }

  if (!customElements.get('keel-upload')) customElements.define('keel-upload', KeelUpload);
})();
