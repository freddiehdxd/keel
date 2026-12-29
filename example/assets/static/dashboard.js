// Daily buckets run from the previous period through today in UTC.
(() => {
  const root = document.querySelector('.insights[data-today]');
  if (!root || root.dataset.ready) return;
  root.dataset.ready = 'true';
  const cards = [...root.querySelectorAll('.metric')];
  const series = cards.map(card => JSON.parse(card.dataset.days));
  const names = cards.map(card => card.querySelector('.metric-label').textContent.trim());
  const days = series[0].length / 2;
  const admin = root.dataset.admin === 'true';
  const units = cards.map(card => card.dataset.unit);
  const money = cards.map(card => {
    const currency = card.dataset.unit;
    if (!/^[A-Z]{3}$/.test(currency)) return null;
    const decimals = Number(card.dataset.decimals);
    const formatter = new Intl.NumberFormat('en-US', {
      style: 'currency', currency, minimumFractionDigits: decimals, maximumFractionDigits: decimals
    });
    return n => formatter.format(n / 10 ** decimals);
  });
  const date = i => new Date(Date.parse(root.dataset.today) - (days - 1 - i) * 86400000);
  const short = new Intl.DateTimeFormat(document.documentElement.lang, {
    month: 'short', day: 'numeric', timeZone: 'UTC'
  });
  const svg = (parent, tag, attrs, text) => {
    const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
    for (const [key, value] of Object.entries(attrs)) el.setAttribute(key, value);
    if (text != null) el.textContent = text;
    parent.append(el);
    return el;
  };
  function line(parent, points, bottom, fillID) {
    let path = 'M' + points[0].join(' ');
    for (let i = 1; i < points.length; i++) {
      const [x, y] = points[i], [px, py] = points[i-1];
      const step = (x - px) * .38;
      path += ' C' + [px + step, py, x - step, y, x, y].join(' ');
    }
    if (fillID) {
      const gradient = svg(parent, 'linearGradient', { id: fillID, x2: 0, y2: 1 });
      for (const [offset, opacity] of [[0, .2], [1, .005]]) {
        svg(gradient, 'stop', {offset, 'stop-color': 'currentColor', 'stop-opacity': opacity});
      }
      const area = path + ' V' + bottom + ' H' + points[0][0] + ' Z';
      svg(parent, 'path', {d: area, fill: 'url(#' + fillID + ')'});
    }
    svg(parent, 'path', { d: path, fill: 'none', class: fillID ? 'current' : 'previous',
      'vector-effect': 'non-scaling-stroke' });
  }
  const plot = root.querySelector('.plot');
  const canvas = plot.querySelector('svg');
  const compare = root.querySelector('input[type=checkbox]');
  const cursor = plot.querySelector('input');
  const tip = plot.querySelector('.plot-tip');
  const empty = plot.querySelector('.plot-empty');
  let selected = 0;
  const format = n => {
    if (money[selected]) return money[selected](n);
    if (units[selected] !== 'bytes') return n.toLocaleString();
    const u = Math.max(0, Math.min(4, Math.floor(Math.log2(n || 1)/10)));
    return Number((n / (1024 ** u)).toFixed(1)) + ' ' + ['B','KB','MB','GB','TB'][u];
  };
  function draw() {
    const w = plot.clientWidth, h = plot.clientHeight;
    if (!w || !h) return;
    const values = series[selected], current = values.slice(days);
    const top = 14, base = h - 30, right = w - 20;
    const visible = compare.checked ? values : current;
    const peak = Math.max(4 * 10 ** Number(cards[selected].dataset.decimals), ...visible);
    empty.hidden = visible.some(Boolean);
    empty.textContent = empty.hidden ? '' : (money[selected] ? 'No revenue for these dates' : 'No activity for these dates');
    cursor.hidden = !empty.hidden;
    const unit = units[selected] === 'bytes' ? 2 ** Math.floor(Math.log2(peak / 4)) : 10 ** Math.floor(Math.log10(peak / 4));
    const step = Math.ceil(peak / 4 / unit) * unit;
    const left = Math.max(42, 14 + format(step * 4).length * 7.5);
    const x = i => left + i / (days - 1) * (right - left);
    const y = v => base - v / (step * 4) * (base - top);
    canvas.replaceChildren();
    tip.hidden = true;
    cursor.style.left = left + 'px';
    cursor.style.width = (right - left) + 'px';
    for (let i = 0; i <= 4; i++) {
      const yy = y(i * step);
      svg(canvas, 'line', {x1:left, x2:right, y1:yy, y2:yy, class:'guide'});
      svg(canvas, 'text', {x:left-10, y:yy+4, 'text-anchor':'end'}, format(i*step));
    }
    const count = Math.min(days-1, Math.max(2, Math.floor((right-left)/104)));
    for (let j=0; j<=count; j++) {
      const i = Math.round((days-1)*j/count);
      svg(canvas, 'text', {x:x(i), y:h-5, 'text-anchor':'middle'}, short.format(date(i)));
    }
    if (!empty.hidden) return;
    const point = (v,i) => [x(i),y(v)];
    if (compare.checked) line(canvas, values.slice(0,days).map(point), base);
    line(canvas, current.map(point), base, 'period-fill');
    const guide = svg(canvas, 'line', {y1:top, y2:base, class:'marker', visibility:'hidden'});
    const dot = svg(canvas, 'circle', {r:5, class:'selected-day'});
    function inspect(visible) {
      const i = Number(cursor.value), xx = x(i);
      dot.setAttribute('cx',xx);
      dot.setAttribute('cy',y(current[i]));
      guide.setAttribute('x1',xx);
      guide.setAttribute('x2',xx);
      guide.setAttribute('visibility',visible ? 'visible' : 'hidden');
      const detail = [short.format(date(i)) + ' · ' + format(current[i])];
      if (compare.checked) detail.push(short.format(date(i-days)) + ' · ' + format(values[i]));
      cursor.setAttribute('aria-valuetext', names[selected] + ', ' + detail.join(', '));
      tip.textContent = detail.join('\n');
      tip.hidden = !visible;
      tip.style.left = Math.max(0, Math.min(w-tip.offsetWidth, xx + 15 + tip.offsetWidth > w ? xx-tip.offsetWidth-15 : xx+15)) + 'px';
      tip.style.top = Math.max(0,y(current[i])-34) + 'px';
    }
    cursor.onpointermove = e => {
      cursor.value = Math.round((days-1)*(e.clientX-cursor.getBoundingClientRect().left)/(right-left));
      inspect(true);
    };
    cursor.onfocus = cursor.oninput = () => inspect(true);
    cursor.onblur = cursor.onpointerleave = () => {
      cursor.value = days-1;
      inspect(false);
    };
    inspect(false);
  }
  cards.forEach((card,i) => {
    const values = series[i].slice(days);
    const low = Math.min(...values), span = Math.max(1, Math.max(...values)-low);
    const points = values.map((v,j) => [240*j/(days-1), 34-31*(v-low)/span]);
    line(card.querySelector('svg.sparkline'),points,38,'spark-'+i);
    card.addEventListener('click', () => {
      selected = i;
      cards.forEach(other => other.setAttribute('aria-pressed',String(card === other)));
      root.dataset.index = i;
      root.querySelector('h2').textContent = names[i];
      const note = root.querySelector('.report-note');
      if (note) note.textContent = [note.dataset.revenue, 'New accounts', 'Unique sign-ins per day', 'Ready files'][i];
      draw();
    });
  });
  root.querySelector('#export').addEventListener('click', () => {
    const headers = admin
      ? ['Revenue (' + units[0] + ')', 'Sign-ups', 'Daily active accounts', 'Uploads']
      : ['Total activity', 'New projects', 'Uploads', 'Bytes uploaded'];
    const rows = [['Date (UTC)', ...headers].join(',')];
    for (let i=0; i<days; i++) {
      rows.push([date(i).toISOString().slice(0,10), ...series.map((s,j) => {
        const value = s[days+i], digits = Number(cards[j].dataset.decimals);
        return money[j] ? (value / 10 ** digits).toFixed(digits) : value;
      })].join(','));
    }
    const url = URL.createObjectURL(new Blob([rows.join('\r\n')], {type:'text/csv'}));
    const link = document.createElement('a');
    link.href = url;
    const sample = root.dataset.sample === 'true';
    link.download = (sample ? 'sample-' : '') + (admin ? 'admin-' : 'workspace-') + root.dataset.today + '.csv';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  });
  const period = document.querySelector('details.period');
  document.addEventListener('click', e => { if (!period.contains(e.target)) period.open = false; });
  period.addEventListener('keydown', e => { if (e.key === 'Escape') period.open = false; });
  compare.addEventListener('change',draw);
  root.querySelector('.report').hidden = false;
  new ResizeObserver(draw).observe(plot);
  draw();
})();
