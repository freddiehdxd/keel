/*
 * The self-test for Options.Reload, started by TestBannerReloadsWhenAsked.
 * The first load answers the banner and does nothing else: the banner must
 * load the page again by itself. The second load reports what it sees.
 *
 * This file is test code. The written rules for Keel's scripts do not apply
 * to it.
 */
'use strict';
(async () => {
  const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
  await customElements.whenDefined('keel-consent');
  const el = document.querySelector('keel-consent');
  const loads = parseInt(await (await fetch('/test/loads')).text(), 10);
  if (!el.hasAttribute('data-decided')) {
    if (loads !== 1) {
      await fetch('/test/report', { method: 'POST', body: JSON.stringify({ error: 'undecided on load ' + loads }) });
      return;
    }
    // Refusing changes nothing the server renders, so the page stays.
    el.querySelector('[data-action="necessary"]').click();
    await sleep(400);
    if (parseInt(await (await fetch('/test/loads')).text(), 10) !== 1) {
      await fetch('/test/report', { method: 'POST', body: JSON.stringify({ error: 'the page reloaded after an answer that changed nothing' }) });
      return;
    }
    document.querySelector('[data-keel-consent-open]').click();
    el.querySelector('[data-action="all"]').click();
    return;
  }
  // Give the deferred optional script its turn.
  for (let i = 0; i < 100 && window.keelTestAnalytics !== true; i++) await sleep(20);
  await fetch('/test/report', {
    method: 'POST',
    body: JSON.stringify({ loads, allowed: el.getAttribute('data-allowed'), analytics: window.keelTestAnalytics === true }),
  });
})();
