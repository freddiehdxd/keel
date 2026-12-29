/*
 * The dropzone's self-test. It runs in a real browser, started by
 * TestDropzoneInARealBrowser: it makes its own files, drives the three
 * dropzones on the page the way a visitor would, and posts what it found to
 * the test. It runs in two stages with a page reload between them, to check
 * that an interrupted upload is resumed.
 *
 * This file is test code. The written rules for Keel's scripts do not apply
 * to it.
 */
'use strict';
(async () => {
  const PART = 64 * 1024;
  const results = [];
  const check = (name, ok, detail) => results.push({ name, ok: !!ok, detail: ok ? '' : String(detail === undefined ? '' : detail) });
  const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
  const until = async (fn, ms = 20000) => {
    const end = Date.now() + ms;
    for (;;) {
      const v = fn();
      if (v) return v;
      if (Date.now() > end) return null;
      await sleep(20);
    }
  };
  const post = (path, body) => fetch(path, { method: 'POST', body });
  const text = async (path) => (await fetch(path)).text();
  const partsSent = async () => parseInt(await text('/test/parts'), 10);
  const statusOf = async (id) => {
    const res = await fetch('/uploads/' + id);
    return res.ok ? (await res.json()).state : String(res.status);
  };

  const violations = [];
  document.addEventListener('securitypolicyviolation', (e) => violations.push(e.violatedDirective + ' ' + e.blockedURI));
  const uploaded = [];
  document.addEventListener('keel:uploaded', (e) => uploaded.push(e.detail));

  // Files with contents that are the same every time for the same seed, so
  // stage two can make "the same file" again.
  const noise = (n, seed) => {
    const b = new Uint8Array(n);
    let x = seed;
    for (let i = 0; i < n; i++) {
      x = (x * 1103515245 + 12345) & 0x7fffffff;
      b[i] = x & 255;
    }
    return b;
  };
  const pdf = (name, n, seed) => {
    const b = noise(n, seed);
    b.set(new TextEncoder().encode('%PDF-1.7\n'));
    return new File([b], name, { type: 'application/pdf' });
  };
  const png = (name, w, h) => new Promise((resolve) => {
    const canvas = document.createElement('canvas');
    canvas.width = w;
    canvas.height = h;
    const g = canvas.getContext('2d');
    g.fillStyle = '#2b59e3';
    g.fillRect(0, 0, w, h);
    g.fillStyle = '#ffffff';
    g.fillRect(0, 0, w / 2, h / 2);
    canvas.toBlob((blob) => resolve(new File([blob], name, { type: 'image/png' })), 'image/png');
  });

  const pick = (zone, files) => {
    const dt = new DataTransfer();
    files.forEach((f) => dt.items.add(f));
    const input = zone.querySelector('[data-input]');
    input.files = dt.files;
    input.dispatchEvent(new Event('change', { bubbles: true }));
  };
  const rows = (zone) => Array.from(zone.querySelectorAll('[data-file]'));
  const rowOf = (zone, name) => rows(zone).find((r) => r.querySelector('[data-name]').textContent === name);
  const state = (row) => row.getAttribute('data-state');
  const detail = (row) => row.querySelector('[data-detail]').textContent;
  const bar = (row) => row.querySelector('[data-progress]');
  const button = (row, action) => row.querySelector('button[data-action="' + action + '"]');
  const done = (row, ms) => until(() => state(row) === 'done' || state(row) === 'failed' || state(row) === 'refused', ms);

  const many = document.getElementById('many');
  const pair = document.getElementById('pair');
  const single = document.getElementById('single');
  [many, pair, single].forEach((zone) => {
    zone.setAttribute('retry-wait', '40');
    zone.setAttribute('poll-wait', '60');
  });
  const stage = new URL(location.href).searchParams.get('stage') || '1';

  async function stageOne() {
    check('the page has three dropzones that were upgraded', many && pair && single && customElements.get('keel-upload'));

    // A small file.
    pick(many, [pdf('small.pdf', 5000, 1)]);
    let row = await until(() => rowOf(many, 'small.pdf'));
    check('a picked file gets a row', row);
    await done(row);
    check('a small file uploads', state(row) === 'done', state(row) + ': ' + detail(row));
    check('the row says it is uploaded', detail(row) === 'Uploaded', detail(row));
    check('the progress bar is hidden when done', bar(row).hidden);
    const small = uploaded.find((d) => d.name === 'small.pdf');
    check('keel:uploaded fires with the file id', small && /^[a-z2-7]{26}$/.test(small.id) && small.kind === 'doc', JSON.stringify(small));
    check('the site says the file is ready', small && (await statusOf(small.id)) === 'ready');
    check('the status line announces it', many.querySelector('[data-status]').textContent === 'small.pdf uploaded', many.querySelector('[data-status]').textContent);
    check('row buttons are labelled with the file name', button(row, 'remove').getAttribute('aria-label') === 'Remove: small.pdf', button(row, 'remove').getAttribute('aria-label'));

    // Removing a finished row leaves the file where it is.
    button(row, 'remove').focus();
    button(row, 'remove').click();
    check('removing a finished row takes it out of the list', !rowOf(many, 'small.pdf'));
    check('focus moves to the file input, not nowhere', document.activeElement === many.querySelector('[data-input]'));
    await sleep(150);
    check('removing a finished row does not delete the file', small && (await statusOf(small.id)) === 'ready');

    // Seven parts, sent slowly, so progress can be watched.
    await post('/test/slow?ms=200');
    pick(many, [pdf('seven.pdf', 6 * PART + 500, 2)]);
    row = await until(() => rowOf(many, 'seven.pdf'));
    const seen = new Set();
    // The server can finish checking between polls. Each state the row
    // leaves is recorded even if several changes arrive in one batch.
    const states = new Set([state(row)]);
    const changes = new MutationObserver((records) => {
      for (const record of records) states.add(record.oldValue);
      states.add(state(row));
    });
    changes.observe(row, { attributeFilter: ['data-state'], attributeOldValue: true });
    await until(() => {
      seen.add(bar(row).value);
      return state(row) === 'done' || state(row) === 'failed';
    }, 30000);
    changes.disconnect();
    check('a file in seven parts uploads', state(row) === 'done', state(row) + ': ' + detail(row));
    check('progress moves while it uploads', Array.from(seen).some((v) => v > 0 && v < 100), Array.from(seen).join(','));
    check('the row passes through uploading and checking', states.has('uploading') && states.has('checking'), Array.from(states).join(','));

    // Pause and resume.
    pick(many, [pdf('pause.pdf', 6 * PART - 100, 3)]);
    row = await until(() => rowOf(many, 'pause.pdf'));
    await until(() => state(row) === 'uploading' && row.getAttribute('data-id') && bar(row).value > 0);
    const pausedId = row.getAttribute('data-id');
    button(row, 'pause').focus();
    button(row, 'pause').click();
    check('focus stays in the row when the pause button goes away', document.activeElement === button(row, 'resume'), document.activeElement && document.activeElement.outerHTML.slice(0, 60));
    check('pause shows the paused state', state(row) === 'paused' && detail(row).startsWith('Paused'), state(row) + ': ' + detail(row));
    check('a paused row offers resume, not pause', !button(row, 'resume').hidden && button(row, 'pause').hidden);
    await sleep(500);
    const before = await partsSent();
    await sleep(700);
    check('nothing is sent while paused', (await partsSent()) === before, before + ' then ' + (await partsSent()));
    check('a paused upload is still waiting at the site', (await statusOf(pausedId)) === 'pending');
    button(row, 'resume').click();
    await done(row, 30000);
    check('a resumed upload finishes', state(row) === 'done', state(row) + ': ' + detail(row));
    check('resuming carries on the same upload', row.getAttribute('data-id') === pausedId, row.getAttribute('data-id') + ' vs ' + pausedId);

    // Pause and resume in one breath, before the paused requests have wound
    // down: a quick double click, since Resume appears where Pause was.
    pick(many, [pdf('quick.pdf', 6 * PART - 300, 31)]);
    row = await until(() => rowOf(many, 'quick.pdf'));
    await until(() => state(row) === 'uploading' && row.getAttribute('data-id'));
    const quick = new Set();
    new MutationObserver(() => quick.add(state(row))).observe(row, { attributes: true, attributeFilter: ['data-state'] });
    button(row, 'pause').click();
    button(row, 'resume').focus();
    button(row, 'resume').click();
    check('focus stays in the row when the resume button goes away', row.contains(document.activeElement) && !document.activeElement.hidden, document.activeElement && document.activeElement.tagName);
    await done(row, 30000);
    check('pausing and resuming at once still finishes', state(row) === 'done' && !quick.has('failed'), state(row) + ' via ' + Array.from(quick).join('>'));

    // Cancel.
    pick(many, [pdf('cancel.pdf', 4 * PART, 4)]);
    row = await until(() => rowOf(many, 'cancel.pdf'));
    await until(() => state(row) === 'uploading' && row.getAttribute('data-id'));
    const cancelled = row.getAttribute('data-id');
    button(row, 'remove').click();
    check('removing an unfinished upload takes its row away', !rowOf(many, 'cancel.pdf'));
    check('the site discards a cancelled upload', await until(async () => (await statusOf(cancelled)) === '404', 5000) !== null || (await statusOf(cancelled)) === '404', await statusOf(cancelled));
    await post('/test/slow?ms=0');

    // One failure is retried without the visitor noticing.
    await post('/test/fail?n=1');
    pick(many, [pdf('flaky.pdf', 5000, 5)]);
    row = await until(() => rowOf(many, 'flaky.pdf'));
    const flaky = new Set();
    await until(() => {
      flaky.add(state(row));
      return state(row) === 'done' || state(row) === 'failed';
    });
    check('one failed part is retried by itself', state(row) === 'done' && !flaky.has('failed'), Array.from(flaky).join(','));

    // Three failures stop the upload; Retry carries on.
    const triesBefore = await partsSent();
    await post('/test/fail?n=3');
    pick(many, [pdf('retry.pdf', 5000, 6)]);
    row = await until(() => rowOf(many, 'retry.pdf'));
    await done(row);
    check('a part that keeps failing stops the upload', state(row) === 'failed', state(row) + ': ' + detail(row));
    check('a part is tried three times before giving up', (await partsSent()) - triesBefore === 3, (await partsSent()) - triesBefore);
    check('a failed row says so and offers retry', detail(row).length > 0 && !button(row, 'retry').hidden && button(row, 'pause').hidden, detail(row));
    button(row, 'retry').click();
    await until(() => state(row) === 'done', 20000);
    check('retry finishes the upload', state(row) === 'done', state(row) + ': ' + detail(row));

    // Refusals before anything is sent.
    const sentBefore = await partsSent();
    pick(many, [new File([new Uint8Array(2 * 1024 * 1024 + 1)], 'huge.pdf', { type: 'application/pdf' })]);
    row = await until(() => rowOf(many, 'huge.pdf'));
    check('a file over the limit is refused at once', state(row) === 'refused' && detail(row).includes('too large') && detail(row).includes('2 MB'), state(row) + ': ' + detail(row));
    check('a refused row only offers remove', !button(row, 'remove').hidden && button(row, 'retry').hidden && button(row, 'pause').hidden && bar(row).hidden);
    pick(many, [new File(['hello'], 'notes.txt', { type: 'text/plain' })]);
    row = await until(() => rowOf(many, 'notes.txt'));
    check('a file of an obviously wrong type is refused at once', state(row) === 'refused' && detail(row).includes('PDF'), state(row) + ': ' + detail(row));
    check('nothing was asked of the site for either', row.getAttribute('data-id') === '');
    pick(many, [new File([], 'empty.pdf', { type: 'application/pdf' })]);
    row = await until(() => rowOf(many, 'empty.pdf'));
    check('an empty file is refused at once', state(row) === 'refused' && detail(row).includes('empty'), state(row) + ': ' + detail(row));

    // A file that lies about itself is refused by the site, from its bytes,
    // before any part is uploaded.
    pick(many, [new File(['<html><script>alert(1)</script></html>'], 'page.pdf', { type: 'application/pdf' })]);
    row = await until(() => rowOf(many, 'page.pdf'));
    await done(row);
    check('a page dressed as a PDF is refused by the site', state(row) === 'refused' && detail(row).includes('Choose PDF'), state(row) + ': ' + detail(row));
    check('no part of a refused file was sent', (await partsSent()) === sentBefore, sentBefore + ' then ' + (await partsSent()));

    // Too many files, and two at once.
    pick(pair, [pdf('one.pdf', 3000, 7), pdf('two.pdf', 3000, 8), pdf('three.pdf', 3000, 9)]);
    await until(() => rows(pair).length === 3);
    const three = rowOf(pair, 'three.pdf');
    check('a file beyond the dropzone\'s limit is refused', three && state(three) === 'refused' && detail(three).includes('2'), three ? detail(three) : 'no row');
    await done(rowOf(pair, 'one.pdf'));
    await done(rowOf(pair, 'two.pdf'));
    check('two files upload side by side', state(rowOf(pair, 'one.pdf')) === 'done' && state(rowOf(pair, 'two.pdf')) === 'done');
    check('each fires its own event', uploaded.some((d) => d.name === 'one.pdf') && uploaded.some((d) => d.name === 'two.pdf'));

    // A picture: previewed from the visitor's own device, then uploaded.
    pick(single, [await png('photo.png', 40, 30)]);
    row = await until(() => rowOf(single, 'photo.png'));
    const img = row.querySelector('[data-preview-image]');
    await until(() => img.naturalWidth > 0, 5000);
    check('a picked picture is previewed', !img.hidden && img.src.startsWith('blob:') && img.naturalWidth === 40, img.src.slice(0, 12) + ' ' + img.naturalWidth);
    check('the preview replaces the file icon', row.querySelector('[data-preview-icon]').hidden);
    await done(row);
    check('a picture uploads and is resized by the site', state(row) === 'done', state(row) + ': ' + detail(row));
    const photo = uploaded.find((d) => d.name === 'photo.png');
    check('the site reports the picture\'s size', photo && photo.file.width === 40 && photo.file.height === 30, JSON.stringify(photo));
    pick(single, [await png('second.png', 20, 20)]);
    await until(() => rowOf(single, 'second.png'));
    check('a single-file dropzone keeps only the latest file', rows(single).length === 1 && !rowOf(single, 'photo.png'), rows(single).length);
    await done(rowOf(single, 'second.png'));
    check('the replacement uploads', state(rowOf(single, 'second.png')) === 'done');

    // Dropping.
    const dt = new DataTransfer();
    dt.items.add(pdf('dropped.pdf', 3000, 10));
    const over = new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: dt });
    many.querySelector('[data-drop]').dispatchEvent(over);
    check('dragging a file over the dropzone marks it', over.defaultPrevented && many.hasAttribute('data-over'));
    many.querySelector('[data-drop]').dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer: dt }));
    check('dropping clears the mark', !many.hasAttribute('data-over'));
    row = await until(() => rowOf(many, 'dropped.pdf'));
    await done(row);
    check('a dropped file uploads', row && state(row) === 'done', row ? state(row) + ': ' + detail(row) : 'no row');
    const words = new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: new DataTransfer() });
    many.querySelector('[data-drop]').dispatchEvent(words);
    check('dragging something that is not a file is left alone', !words.defaultPrevented && !many.hasAttribute('data-over'));

    check('nothing broke the page\'s security policy in stage one', violations.length === 0, violations.join('; '));

    // Start an upload and leave the page in the middle of it.
    // Thirty parts, slowly, so it is far from finished when the page goes.
    await post('/test/slow?ms=300');
    pick(many, [pdf('resume.pdf', 30 * PART - 7, 77)]);
    row = await until(() => rowOf(many, 'resume.pdf'));
    await until(() => state(row) === 'uploading' && row.getAttribute('data-id') && bar(row).value >= 30);
    await post('/test/note', JSON.stringify({ id: row.getAttribute('data-id'), sent: await partsSent(), results }));
    location.href = '/test?stage=2';
  }

  async function stageTwo() {
    await post('/test/slow?ms=0');
    const note = await (await fetch('/test/note')).json();
    const earlier = (note && note.results) || [];
    check('stage one handed over to stage two', note && note.id, JSON.stringify(note).slice(0, 80));
    check('the interrupted upload is still waiting at the site', note && (await statusOf(note.id)) === 'pending');
    // Let requests the old page left in flight land before counting.
    await sleep(600);
    const sentBefore = await partsSent();
    pick(many, [pdf('resume.pdf', 30 * PART - 7, 77)]);
    const row = await until(() => rowOf(many, 'resume.pdf'));
    await until(() => row.getAttribute('data-id'));
    check('the same file picked again resumes the same upload', note && row.getAttribute('data-id') === note.id, row.getAttribute('data-id'));
    await done(row, 30000);
    check('the resumed upload finishes', state(row) === 'done', state(row) + ': ' + detail(row));
    const resent = (await partsSent()) - sentBefore;
    check('parts the site already had are not sent again', resent >= 1 && resent <= 24, resent + ' of 30 sent');
    check('the finished file is ready', note && (await statusOf(note.id)) === 'ready');
    check('nothing broke the page\'s security policy in stage two', violations.length === 0, violations.join('; '));
    await post('/test/report', JSON.stringify(earlier.concat(results)));
  }

  try {
    if (stage === '2') await stageTwo();
    else await stageOne();
  } catch (err) {
    check('the self-test ran to the end', false, (err && err.stack) || err);
    let earlier = [];
    try {
      const note = await (await fetch('/test/note')).json();
      earlier = stage === '2' && note && note.results ? note.results : [];
    } catch (_) {
      earlier = [];
    }
    await post('/test/report', JSON.stringify(earlier.concat(results)));
  }
})();
