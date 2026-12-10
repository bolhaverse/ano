// ano: the share card. Drawn in the browser from #card-data (card.go), in the page's
// current theme; nothing is sent anywhere. Only the person's own numbers and post go in.
(() => {
  const $ = (id) => document.getElementById(id);
  const src = $('card-data');
  const canvas = $('card');
  if (!src || !canvas || !canvas.getContext) return;
  let d;
  try { d = JSON.parse(src.textContent); } catch { return; }

  const W = 1200, H = 675, SCALE = 2, X = 64, R = W - 64;
  const SANS = 'Ubuntu, system-ui, sans-serif';
  const MONO = '"Ubuntu Mono", ui-monospace, monospace';

  function token(name) {
    // resolve a colour token through a probe, so the canvas gets a colour it understands
    const p = document.createElement('span');
    p.hidden = true;
    document.body.append(p);
    p.style.color = `var(${name})`;
    const c = getComputedStyle(p).color;
    p.remove();
    return c;
  }

  async function fontsReady() {
    const want = ['400 25px Ubuntu', '700 60px Ubuntu', '400 22px "Ubuntu Mono"', '700 22px "Ubuntu Mono"'];
    await Promise.all(want.map((f) => document.fonts.load(f).catch(() => null)));
  }

  async function draw() {
    await fontsReady();
    canvas.width = W * SCALE;
    canvas.height = H * SCALE;
    const g = canvas.getContext('2d');
    g.setTransform(SCALE, 0, 0, SCALE, 0, 0);
    const col = {
      paper: token('--paper'), surface: token('--surface'), border: token('--border'), text: token('--text'),
      dim: token('--text-dim'), faint: token('--text-faint'), accent: token('--accent'),
      strong: token('--accent-strong'), soft: token('--accent-soft'), on: token('--on-accent'),
    };
    const font = (w, px, fam = SANS) => { g.font = `${w} ${px}px ${fam}`; };
    const spacing = (em, px) => { if ('letterSpacing' in g) g.letterSpacing = `${em * px}px`; };
    const text = (s, x, y, color, align = 'left') => { g.fillStyle = color; g.textAlign = align; g.fillText(s, x, y); };
    const round = (x, y, w, h, r, fill, stroke) => {
      g.beginPath(); g.roundRect(x, y, w, h, r);
      if (fill) { g.fillStyle = fill; g.fill(); }
      if (stroke) { g.strokeStyle = stroke; g.lineWidth = 1.5; g.stroke(); }
    };

    // paper and the bubbles
    g.fillStyle = col.paper; g.fillRect(0, 0, W, H);
    const glow = g.createRadialGradient(1000, 40, 0, 1080, 100, 260);
    // fade to the same colour, transparent: through black it would leave a grey smudge
    const clear = col.soft.replace(/^rgba?\(([^,]+),([^,]+),([^,)]+).*$/, 'rgba($1,$2,$3,0)');
    glow.addColorStop(0, col.soft); glow.addColorStop(1, clear);
    g.fillStyle = glow; g.beginPath(); g.arc(1080, 100, 260, 0, Math.PI * 2); g.fill();
    g.strokeStyle = col.accent; g.lineWidth = 3;
    g.globalAlpha = 0.55; g.beginPath(); g.arc(1070, 120, 60, 0, Math.PI * 2); g.stroke();
    g.globalAlpha = 0.35; g.beginPath(); g.arc(977, 173, 23, 0, Math.PI * 2); g.stroke();
    g.globalAlpha = 1;
    g.textBaseline = 'alphabetic';

    // kicker, title, who
    g.fillStyle = col.accent; g.beginPath(); g.arc(X + 13, 61, 13, 0, Math.PI * 2); g.fill();
    font(400, 22, MONO); spacing(0.14, 22);
    text(d.kicker.toUpperCase(), X + 40, 69, col.dim);
    spacing(-0.02, 60); font(700, 60);
    const a = `${d.title_a} `;
    text(a, X, 140, col.text);
    text(d.title_b, X + g.measureText(a).width, 140, col.accent);
    spacing(0, 26); font(400, 26, MONO);
    text(d.acct, X, 186, col.dim);

    // the four numbers
    const gap = 18, bw = (R - X - gap * 3) / 4, by = 219, bh = 131;
    d.stats.forEach((s, i) => {
      const bx = X + i * (bw + gap);
      const first = i === 0;
      round(bx, by, bw, bh, 22, first ? col.accent : col.surface, first ? null : col.border);
      spacing(-0.02, 56); font(700, 56);
      text(s.v, bx + 24, by + 72, first ? col.on : col.text);
      spacing(0.08, 19); font(400, 19, MONO);
      g.globalAlpha = first ? 0.75 : 1;
      text(s.l.toUpperCase(), bx + 24, by + 106, first ? col.on : col.dim);
      g.globalAlpha = 1;
    });

    // chips, wrapping to a second line if they need it
    spacing(0, 21);
    let cx = X, cy = 372;
    const ch = 40, pad = 18;
    for (const c of d.chips) {
      font(400, 21, MONO); const wa = g.measureText(c.a).width, wc = g.measureText(c.c).width;
      font(700, 21, MONO); const wb = g.measureText(c.b).width;
      const w = pad * 2 + wa + wb + wc;
      if (cx + w > R && cx > X) { cx = X; cy += ch + 12; }
      round(cx, cy, w, ch, 20, null, col.border);
      let tx = cx + pad;
      const ty = cy + 27;
      font(400, 21, MONO); text(c.a, tx, ty, col.dim); tx += wa;
      font(700, 21, MONO); text(c.b, tx, ty, col.text); tx += wb;
      font(400, 21, MONO); text(c.c, tx, ty, col.dim);
      cx += w + 14;
    }

    // the most liked post: two lines at most, cut with an ellipsis
    if (d.quote) {
      const qy = cy + ch + 25;
      font(400, 25);
      const room = Math.max(0, Math.min(2, Math.floor((575 - qy - 24) / 34)));
      const lines = [];
      let line = '';
      for (const w of d.quote.text.split(/\s+/).filter(Boolean)) {
        const t = line ? `${line} ${w}` : w;
        if (line && g.measureText(t).width > 930) { lines.push(line); line = w; } else line = t;
      }
      if (line) lines.push(line);
      if (lines.length > room) {
        lines.length = room;
        let last = lines[room - 1] || '';
        while (last && g.measureText(`${last}…`).width > 930) last = last.slice(0, -1);
        if (room) lines[room - 1] = `${last.trimEnd()}…`;
      }
      if (lines.length && room > 0) {
        g.fillStyle = col.accent; g.fillRect(X, qy, 5, 34 + lines.length * 34);
        spacing(0.08, 18); font(400, 18, MONO);
        const lab = `${d.quote.label.toUpperCase()} · `;
        text(lab, X + 27, qy + 22, col.dim);
        font(700, 18, MONO);
        text(`♥ ${d.quote.favs} · ⇄ ${d.quote.boosts}`, X + 27 + g.measureText(lab).width, qy + 22, col.strong);
        spacing(0, 25); font(400, 25);
        lines.forEach((l, i) => text(l, X + 27, qy + 58 + i * 34, col.text));
      }
    }

    // foot
    spacing(0, 26); font(700, 26, MONO);
    text(d.url, X, 630, col.strong);
    spacing(0, 18); font(400, 18, MONO);
    d.foot.slice().reverse().forEach((f, i) => text(f, R, 630 - i * 25, col.faint, 'right'));
  }

  const blob = () => new Promise((ok, bad) => canvas.toBlob((b) => (b ? ok(b) : bad(new Error('blob'))), 'image/png'));

  function download(b) {
    const a = document.createElement('a');
    a.href = URL.createObjectURL(b);
    a.download = d.file;
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  }

  function copyAlt() {
    const btn = $('card-copy');
    return navigator.clipboard.writeText(d.alt).then(() => {
      if (btn && btn.dataset.done) btn.textContent = btn.dataset.done;
    }).catch(() => null);
  }

  draw().then(async () => {
    // the public page has only the download button
    const show = (id) => { if ($(id)) $(id).hidden = false; };
    show('card-box'); show('card-how'); show('card-download'); show('card-post');
    if (navigator.clipboard) show('card-copy');
    const probe = new File([''], 'a.png', { type: 'image/png' });
    // the system's share sheet only on a phone or tablet: on a computer it has no Mastodon
    const touch = window.matchMedia && window.matchMedia('(pointer: coarse)').matches;
    if (touch && navigator.canShare && navigator.canShare({ files: [probe] })) show('card-share');
  }).catch(() => null);

  const on = (id, fn) => { if ($(id)) $(id).addEventListener('click', fn); };
  on('card-download', () => blob().then(download).catch(() => null));
  on('card-copy', copyAlt);
  on('card-share', async () => {
    try {
      const file = new File([await blob()], d.file, { type: 'image/png' });
      await copyAlt(); // the description goes to the clipboard, to paste as the image's alt text
      await navigator.share({ files: [file], text: d.text });
    } catch { /* cancelled */ }
  });
  // post the card on the instance (post.go): the server keeps it and sends us to authorize
  const form = $('card-post');
  if (form) {
    form.addEventListener('submit', async (e) => {
      e.preventDefault();
      const btn = form.querySelector('button');
      const msg = $('card-post-msg');
      const label = btn.textContent;
      btn.disabled = true;
      btn.textContent = form.dataset.busy;
      try {
        const fd = new FormData(form);
        fd.append('image', await blob(), d.file);
        const res = await fetch('/card/post', { method: 'POST', body: fd, credentials: 'same-origin' });
        if (!res.ok) throw new Error(String(res.status));
        const { go } = await res.json();
        if (typeof go !== 'string' || !go.startsWith('https://')) throw new Error('go');
        window.location.assign(go);
      } catch (err) {
        console.error('ano: posting the card', err);
        msg.textContent = form.dataset.fail;
        msg.classList.add('fail');
        btn.disabled = false;
        btn.textContent = label;
      }
    });
  }

  // the theme can change while the page is open
  if (window.matchMedia) window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => draw().catch(() => null));
})();
