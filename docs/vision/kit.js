// Icons and wires for the vision figures.
// Icons: <svg class="icon"><use href="#i-laptop"/></svg>. Wires: data-wire="otherId" on an element draws a line
// from that element to it, clipped at both edges (or from a side: data-side / data-other-side = left|right|top|bottom); data-label, data-at (0..1), data-class ("accent dashed"),
// data-packets ("0.3 0.6"). A round element sets data-radius so its wire ends on the circle.
const ICONS = {
  phone: '<rect x="7" y="2.5" width="10" height="19" rx="2.6"/><path d="M10.6 18.6h2.8"/>',
  laptop: '<rect x="4.5" y="5" width="15" height="10.5" rx="1.4"/><path d="M2.5 18.5h19l-1.6-3h-15.8z"/>',
  server: '<rect x="4" y="3.5" width="16" height="7" rx="1.6"/><rect x="4" y="13.5" width="16" height="7" rx="1.6"/><circle cx="7.6" cy="7" r=".9"/><circle cx="7.6" cy="17" r=".9"/><path d="M11.5 7h5M11.5 17h5"/>',
  desktop: '<rect x="2.8" y="4" width="18.4" height="12.2" rx="1.6"/><path d="M12 16.2v3.6M8.2 19.8h7.6"/>',
  tower: '<rect x="6.5" y="2.8" width="11" height="18.4" rx="1.6"/><circle cx="12" cy="8.2" r="2.3"/><path d="M9.6 15.5h4.8M9.6 18h4.8"/>',
  cloud: '<path d="M7.2 18.5h9.9a4.1 4.1 0 0 0 .5-8.15 5.9 5.9 0 0 0-11.3 1.2 3.5 3.5 0 0 0 .9 6.95z"/>',
  terminal: '<rect x="2.8" y="4" width="18.4" height="16" rx="2"/><path d="M7 9.5l3 2.6-3 2.6M12.5 15h4.5"/>',
  person: '<circle cx="12" cy="7.8" r="3.6"/><path d="M4.8 20.5c1.4-4.2 4-6 7.2-6s5.8 1.8 7.2 6"/>',
};

const sprite = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
sprite.setAttribute('style', 'position:absolute;width:0;height:0');
sprite.innerHTML = Object.entries(ICONS).map(([id, d]) =>
  `<symbol id="i-${id}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">${d}</symbol>`).join('');
document.body.prepend(sprite);

function edge(el, toward) {
  const r = el.getBoundingClientRect();
  const c = { x: r.left + r.width / 2, y: r.top + r.height / 2 };
  const dx = toward.x - c.x, dy = toward.y - c.y, len = Math.hypot(dx, dy) || 1;
  if (el.dataset.radius) { const k = Number(el.dataset.radius) / len; return { x: c.x + dx * k, y: c.y + dy * k }; }
  const pad = 6, t = Math.min((r.width / 2 + pad) / Math.abs(dx || 1e-9), (r.height / 2 + pad) / Math.abs(dy || 1e-9));
  return { x: c.x + dx * t, y: c.y + dy * t };
}
function side(el, s) {
  const r = el.getBoundingClientRect(), pad = 6;
  return { left: { x: r.left - pad, y: r.top + r.height / 2 }, right: { x: r.right + pad, y: r.top + r.height / 2 },
    top: { x: r.left + r.width / 2, y: r.top - pad }, bottom: { x: r.left + r.width / 2, y: r.bottom + pad } }[s];
}
const centre = (el) => { const r = el.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; };

function wires() {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('class', 'wires');
  document.body.prepend(svg);
  for (const el of document.querySelectorAll('[data-wire]')) {
    for (const id of el.dataset.wire.split(' ')) {
      const other = document.getElementById(id);
      if (!other) continue;
      const a = el.dataset.side ? side(el, el.dataset.side) : edge(el, centre(other));
      const b = el.dataset.otherSide ? side(other, el.dataset.otherSide) : edge(other, centre(el));
      const line = document.createElementNS(svg.namespaceURI, 'line');
      Object.entries({ x1: a.x, y1: a.y, x2: b.x, y2: b.y }).forEach(([k, v]) => line.setAttribute(k, v));
      line.setAttribute('class', el.dataset.class || '');
      svg.append(line);
      for (const p of (el.dataset.packets || '').split(' ').filter(Boolean)) {
        const t = Number(p), dot = document.createElementNS(svg.namespaceURI, 'circle');
        dot.setAttribute('cx', a.x + (b.x - a.x) * t); dot.setAttribute('cy', a.y + (b.y - a.y) * t); dot.setAttribute('r', 3.6);
        dot.setAttribute('class', 'packet');
        svg.append(dot);
      }
      if (el.dataset.label) {
        const t = Number(el.dataset.at || 0.5), label = document.createElement('div');
        label.className = 'wire-label ' + (el.dataset.labelClass || '');
        label.textContent = el.dataset.label;
        label.style.left = `${a.x + (b.x - a.x) * t}px`; label.style.top = `${a.y + (b.y - a.y) * t}px`;
        document.body.append(label);
      }
    }
  }
}
document.fonts.ready.then(() => { wires(); document.body.dataset.ready = '1'; });
