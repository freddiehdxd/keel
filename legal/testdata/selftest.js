/*
 * The consent banner's self-test. It runs in a real browser, started by
 * TestBannerInARealBrowser: it uses the banner the way a visitor would and
 * posts what it found to the test. It runs in five stages with a page
 * reload between them, because what matters is what the next page load
 * sees: whether the answer survived, and what the server put in the page.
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
      const v = await fn();
      if (v) return v;
      if (Date.now() > end) return null;
      await sleep(20);
    }
  };
  const post = (path, body) => fetch(path, { method: 'POST', body });
  const kept = async () => parseInt(await (await fetch('/test/kept')).text(), 10);

  const violations = [];
  document.addEventListener('securitypolicyviolation', (e) => violations.push(e.violatedDirective + ' ' + e.blockedURI));
  const events = [];
  document.addEventListener('keel:consent', (e) => events.push(e.detail));

  const stage = new URL(location.href).searchParams.get('stage') || '1';
  await customElements.whenDefined('keel-consent');
  const el = document.querySelector('keel-consent');
  const banner = el.querySelector('[data-banner]');
  const choices = el.querySelector('[data-choices]');
  const title = banner.querySelector('h2');
  const button = (action) => el.querySelector('[data-action="' + action + '"]');
  const box = (key) => el.querySelector('input[data-category][value="' + key + '"]');
  const settings = document.querySelector('[data-keel-consent-open]');
  const server = document.getElementById('server');
  const version = el.getAttribute('version');
  const cookie = () => {
    const pair = document.cookie.split('; ').find((p) => p.startsWith('keel_consent='));
    return pair ? pair.slice('keel_consent='.length) : '';
  };
  const cookieKeys = () => cookie().split(':')[2];
  const press = (target, key) => target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
  const loaded = (name) => window['keelTest' + name] === true;
  const inPage = (name) => !!document.querySelector('script[src*="' + name + '"]');
  const next = async (n) => {
    const earlier = (await (await fetch('/test/note')).json()) || [];
    await post('/test/note', JSON.stringify(earlier.concat(results)));
    location.href = '/test?stage=' + n;
  };

  async function stageOne() {
    check('the banner shows to a visitor who has not answered', !banner.hidden);
    check('it starts with the short form', choices.hidden && button('choose').getAttribute('aria-expanded') === 'false');
    check('there is nothing to close before an answer', button('close').hidden);
    check('the settings control is shown once the script runs', settings && !settings.hidden);
    check('no consent cookie exists before an answer', cookie() === '', document.cookie);
    check('the server saw no answer', server.dataset.decided === 'false' && server.dataset.allowed === '', server.dataset.allowed);
    check('no optional script is in the page', !inPage('analytics') && !inPage('marketing') && !loaded('Analytics') && !loaded('Marketing'));
    check('the element refuses every category', !el.allowed('analytics') && !el.allowed('marketing') && el.allowed('necessary'));
    check('the element says nothing is decided', !el.hasAttribute('data-decided') && el.getAttribute('data-allowed') === '');
    check('showing the banner does not take focus', document.activeElement === document.body, document.activeElement && document.activeElement.tagName);
    check('the page behind it can still be used', (() => {
      const link = document.getElementById('behind');
      link.focus();
      const ok = document.activeElement === link;
      link.blur();
      return ok;
    })());

    // Every control is one the keyboard already works: real buttons and
    // checkboxes, none taken out of the tab order.
    const controls = Array.from(el.querySelectorAll('[data-action], input[data-category]'));
    check('every control is a native button or checkbox', controls.length === 7 && controls.every((c) => (c.tagName === 'BUTTON' && c.type === 'button') || (c.tagName === 'INPUT' && c.type === 'checkbox')), controls.length);
    check('none is out of the tab order', controls.every((c) => c.tabIndex === 0));
    check('the banner is a named region', banner.tagName === 'SECTION' && document.getElementById(banner.getAttribute('aria-labelledby')) === title);
    check('each checkbox has its label', controls.filter((c) => c.tagName === 'INPUT').every((c) => c.labels.length === 1 && c.labels[0].textContent.trim() !== ''));

    button('necessary').focus();
    press(button('necessary'), 'Escape');
    check('Escape does not dismiss a question that has no answer', !banner.hidden);
    document.activeElement.blur();

    const before = await kept();
    button('necessary').click();
    check('"Necessary only" puts the banner away', banner.hidden);
    check('the answer is in the cookie, with nothing allowed', new RegExp('^' + version + ':[0-9]+:$').test(cookie()), cookie());
    check('the page is told', events.length === 1 && events[0].decided === true && Array.isArray(events[0].allowed) && events[0].allowed.length === 0, JSON.stringify(events));
    check('the element says it is decided', el.hasAttribute('data-decided') && el.getAttribute('data-allowed') === '' && !el.allowed('analytics'));
    check('the answer is announced', el.querySelector('[data-status]').textContent !== '');
    check('the site is asked to keep the cookie', await until(async () => (await kept()) === before + 1), await kept());
    check('the cookie the site set says the same', new RegExp('^' + version + ':[0-9]+:$').test(cookie()), cookie());
    check('nothing broke the page\'s security policy in stage one', violations.length === 0, violations.join('; '));
    await next(2);
  }

  async function stageTwo() {
    check('after a reload the banner stays away', banner.hidden);
    check('the server saw the answer: decided, nothing allowed', server.dataset.decided === 'true' && server.dataset.allowed === '', server.dataset.decided + ' ' + server.dataset.allowed);
    check('after refusing, no optional script is in the page', !inPage('analytics') && !inPage('marketing') && !loaded('Analytics'));

    settings.focus();
    settings.click();
    check('the settings control opens the banner again', !banner.hidden);
    check('reopened, it shows the choices', !choices.hidden && button('choose').getAttribute('aria-expanded') === 'true');
    check('reopened, it can be closed', !button('close').hidden);
    check('focus moves into the banner', document.activeElement === title, document.activeElement && document.activeElement.tagName);
    check('the boxes show the current answer: none', !box('analytics').checked && !box('marketing').checked);

    press(document.activeElement, 'Escape');
    check('Escape puts it away', banner.hidden);
    check('focus goes back to the control that opened it', document.activeElement === settings, document.activeElement && document.activeElement.tagName);
    check('closing changes nothing', cookieKeys() === '' && events.length === 0, cookie());

    el.open();
    check('a script can open it too', !banner.hidden);
    button('all').click();
    check('"Accept all" puts the banner away', banner.hidden);
    check('the cookie lists every category', cookieKeys() === 'analytics.marketing', cookie());
    check('the page is told what is allowed', events.length === 1 && events[0].allowed.join(' ') === 'analytics marketing', JSON.stringify(events));
    check('the element allows both', el.allowed('analytics') && el.allowed('marketing') && el.getAttribute('data-allowed') === 'analytics marketing');
    check('the script itself loaded nothing', !inPage('analytics') && !loaded('Analytics'));
    check('nothing broke the page\'s security policy in stage two', violations.length === 0, violations.join('; '));
    await next(3);
  }

  async function stageThree() {
    check('after accepting, the banner stays away', banner.hidden);
    check('the server saw both categories', server.dataset.decided === 'true' && server.dataset.allowed === 'analytics marketing', server.dataset.allowed);
    check('the optional scripts are in the page and ran', await until(() => loaded('Analytics') && loaded('Marketing')), inPage('analytics') + ' ' + inPage('marketing'));

    settings.click();
    check('the boxes show the current answer: both', box('analytics').checked && box('marketing').checked);
    button('choose').click();
    check('"Choose" folds the choices away', choices.hidden && button('choose').getAttribute('aria-expanded') === 'false');
    button('choose').click();
    check('and shows them again', !choices.hidden && button('choose').getAttribute('aria-expanded') === 'true');
    box('marketing').click();
    check('a box can be unticked', !box('marketing').checked && box('analytics').checked);
    check('unticking is not yet an answer', cookieKeys() === 'analytics.marketing' && events.length === 0);
    button('save').click();
    check('"Save choices" puts the banner away', banner.hidden);
    check('the cookie lists only what stayed ticked', cookieKeys() === 'analytics', cookie());
    check('the page is told about the change', events.length === 1 && events[0].allowed.join(' ') === 'analytics', JSON.stringify(events));
    check('the element refuses what was unticked', el.allowed('analytics') && !el.allowed('marketing'));
    check('nothing broke the page\'s security policy in stage three', violations.length === 0, violations.join('; '));
    await next(4);
  }

  async function stageFour() {
    check('the choice survives a reload', banner.hidden && el.getAttribute('data-allowed') === 'analytics');
    check('the server saw the one category', server.dataset.allowed === 'analytics', server.dataset.allowed);
    check('only the allowed script is in the page', (await until(() => loaded('Analytics'))) && !inPage('marketing') && !loaded('Marketing'));

    settings.click();
    check('the boxes show the current answer: one', box('analytics').checked && !box('marketing').checked);
    box('analytics').click();
    button('close').click();
    check('the close button puts it away', banner.hidden);
    check('closing with a box changed is not an answer', cookieKeys() === 'analytics' && events.length === 0, cookie());
    settings.click();
    check('and the changed box is forgotten', box('analytics').checked);
    button('close').click();

    // The script reads the cookie the way the server does.
    const stamp = Math.floor(Date.now() / 1000);
    const real = cookie();
    const set = (value) => { document.cookie = 'keel_consent=' + value + '; Path=/; SameSite=Lax'; };
    const reads = (value) => { set(value); return el.read(); };
    const no = (name, value) => { const r = reads(value); check('not an answer: ' + name, !r.decided && r.allowed.length === 0, JSON.stringify(r)); };
    no('another version', '0000000000:' + stamp + ':analytics');
    no('too old', version + ':' + (stamp - 181 * 86400) + ':analytics');
    no('from the future', version + ':' + (stamp + 3 * 86400) + ':analytics');
    no('no time', version + '::analytics');
    no('a time that is not a number', version + ':soon:analytics');
    no('too few parts', version + ':' + stamp);
    no('too many parts', version + ':' + stamp + ':analytics:more');
    no('a key with capitals', version + ':' + stamp + ':Analytics');
    no('an empty key', version + ':' + stamp + ':analytics..marketing');
    no('words', 'yes');
    no('far too long', version + ':' + stamp + ':' + new Array(120).fill('analytics').join('.'));
    let r = reads(version + ':' + stamp + ':telemetry.marketing.marketing');
    check('an unknown category is dropped, a repeated one counted once', r.decided && r.allowed.join(' ') === 'marketing', JSON.stringify(r));
    r = reads(version + ':' + stamp + ':');
    check('an answer with nothing allowed is an answer', r.decided && r.allowed.length === 0, JSON.stringify(r));
    set(real);
    check('the real answer is back', el.read().allowed.join(' ') === 'analytics');

    // The site changes what it asks: the old answer is to another question.
    set('0000000000:' + stamp + ':analytics.marketing');
    check('nothing broke the page\'s security policy in stage four', violations.length === 0, violations.join('; '));
    await next(5);
  }

  async function stageFive() {
    check('an answer to an older question is asked again', !banner.hidden);
    check('asked again, it starts with the short form', choices.hidden && button('close').hidden);
    check('the server did not take the old answer', server.dataset.decided === 'false' && server.dataset.allowed === '', server.dataset.allowed);
    check('with an old answer, no optional script is in the page', !inPage('analytics') && !inPage('marketing') && !loaded('Analytics'));
    check('the element refuses every category again', !el.allowed('analytics') && !el.hasAttribute('data-decided'));
    check('nothing broke the page\'s security policy in stage five', violations.length === 0, violations.join('; '));
    const earlier = (await (await fetch('/test/note')).json()) || [];
    await post('/test/report', JSON.stringify(earlier.concat(results)));
  }

  try {
    await { 1: stageOne, 2: stageTwo, 3: stageThree, 4: stageFour, 5: stageFive }[stage]();
  } catch (err) {
    check('stage ' + stage + ' of the self-test ran to the end', false, (err && err.stack) || err);
    let earlier = [];
    try {
      earlier = (await (await fetch('/test/note')).json()) || [];
    } catch (_) {
      earlier = [];
    }
    await post('/test/report', JSON.stringify(earlier.concat(results)));
  }
})();
