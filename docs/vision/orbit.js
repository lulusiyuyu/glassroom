// "You in the middle": one person, five machines on an orbit, each with a small face.
// The ones you @ wake up and answer ✓; the others sleep. Options: window.ORBIT = { night, caption }.
(() => {
  const o = window.ORBIT || {};
  const night = !!o.night;
  const C = { x: 800, y: o.caption ? 432 : 462 };
  const R = o.caption ? 312 : 330; // the orbit is a circle
  const ink = night ? '#e8ecf3' : '#1f2937';
  const accent = night ? '#7cb0ff' : '#2563eb';
  const paper = night ? '#141b2d' : '#ffffff';
  const faint = night ? 'rgba(255,255,255,.14)' : '#e2e8f0';
  const tints = night
    ? ['#1b2742', '#172d2c', '#2e2427', '#242245', '#2c2a22']
    : ['#eaf1ff', '#e6f6ee', '#fdeee5', '#f0ecfd', '#fdf5dc'];
  const blush = night ? 'rgba(255,140,160,.28)' : 'rgba(244,114,142,.28)';
  const ok = night ? '#4ade80' : '#16a34a';

  // Machines, clockwise from the top. awake = tapped by your message.
  const machines = [
    { kind: 'cloud', deg: 270, awake: false },
    { kind: 'server', deg: 342, awake: true },
    { kind: 'tower', deg: 54, awake: true },
    { kind: 'desktop', deg: 126, awake: false },
    { kind: 'laptop', deg: 198, awake: true },
  ].map((m, i) => {
    const a = (m.deg * Math.PI) / 180;
    return { ...m, tint: tints[i], x: C.x + R * Math.cos(a), y: C.y + R * Math.sin(a) };
  });

  const S = 4.5; // one stroke weight everywhere
  const line = `fill="none" stroke="${ink}" stroke-width="${S}" stroke-linecap="round" stroke-linejoin="round"`;
  const shape = `fill="${paper}" stroke="${ink}" stroke-width="${S}" stroke-linejoin="round"`;

  function face(y, awake, s = 1) {
    const e = 10 * s;
    const cheeks = `<circle cx="${-e - 9 * s}" cy="${y + 8 * s}" r="${5 * s}" fill="${blush}"/><circle cx="${e + 9 * s}" cy="${y + 8 * s}" r="${5 * s}" fill="${blush}"/>`;
    if (awake) {
      return `${cheeks}<circle cx="${-e}" cy="${y}" r="${4 * s}" fill="${ink}"/><circle cx="${e}" cy="${y}" r="${4 * s}" fill="${ink}"/>
        <path d="M${-6 * s} ${y + 8 * s} Q0 ${y + 14 * s} ${6 * s} ${y + 8 * s}" ${line} stroke-width="${3.6 * s}"/>`;
    }
    return `${cheeks}<path d="M${-e - 5 * s} ${y} Q${-e} ${y + 5 * s} ${-e + 5 * s} ${y}M${e - 5 * s} ${y} Q${e} ${y + 5 * s} ${e + 5 * s} ${y}" ${line} stroke-width="${3.6 * s}"/>
      <path d="M${-3 * s} ${y + 11 * s} H${3 * s}" ${line} stroke-width="${3.6 * s}"/>`;
  }

  const draw = {
    laptop: (aw) => `<rect x="-42" y="-38" width="84" height="56" rx="9" ${shape}/>
      <path d="M-54 26 H54 L48 36 Q46 39 42 39 H-42 Q-46 39 -48 36 Z" ${shape}/>${face(-12, aw)}`,
    desktop: (aw) => `<path d="M0 22 V36 M-18 38 H18" ${line}/><rect x="-46" y="-44" width="92" height="64" rx="10" ${shape}/>${face(-14, aw)}`,
    server: (aw) => `<rect x="-40" y="-42" width="80" height="40" rx="10" ${shape}/><rect x="-40" y="6" width="80" height="36" rx="10" ${shape}/>
      ${face(-24, aw, 0.85)}<circle cx="-24" cy="24" r="3.6" fill="${ink}"/><path d="M-10 24 H24" ${line} stroke-width="3.6"/>`,
    tower: (aw) => `<rect x="-36" y="-48" width="72" height="96" rx="12" ${shape}/>
      <path d="M-18 -31 H18 M-18 -21 H18" ${line} stroke-width="3.6"/>${face(2, aw, 0.85)}
      <circle cx="0" cy="31" r="4.5" fill="${ink}"/>`,
    cloud: (aw) => `<path d="M-36 26 C-58 26 -60 -4 -38 -8 C-36 -34 -2 -42 10 -20 C30 -32 56 -16 46 6 C62 10 58 26 42 26 Z" ${shape}/>${face(2, aw, 0.9)}`,
  };

  function person() {
    // a bust like an avatar: hair, face, shoulders; the phone held in front
    const x = C.x, y = C.y;
    return `<defs><clipPath id="me"><circle cx="${x}" cy="${y}" r="122"/></clipPath></defs>
      <circle cx="${x}" cy="${y}" r="122" fill="${tints[0]}"/>
      <g clip-path="url(#me)">
        <path d="M${x - 62} ${y + 140} V${y + 100} Q${x - 62} ${y + 54} ${x - 16} ${y + 54} H${x + 16} Q${x + 62} ${y + 54} ${x + 62} ${y + 100} V${y + 140}" ${shape}/>
      </g>
      <circle cx="${x}" cy="${y - 30}" r="42" ${shape}/>
      <path d="M${x - 41} ${y - 38} Q${x - 38} ${y - 74} ${x} ${y - 73} Q${x + 40} ${y - 73} ${x + 41} ${y - 40}
        Q${x + 22} ${y - 46} ${x + 10} ${y - 60} Q${x - 10} ${y - 44} ${x - 41} ${y - 38} Z" fill="${night ? '#0a0f1c' : ink}" stroke="${ink}" stroke-width="${S}" stroke-linejoin="round"/>
      <g transform="translate(${x} ${y - 22})">${face(0, true, 1.0)}</g>
      <g transform="translate(${x + 28} ${y + 88}) rotate(-8)">
        <rect x="-16" y="-27" width="32" height="54" rx="8" fill="${accent}" stroke="${ink}" stroke-width="${S}"/>
        <path d="M-5 -18 H5" stroke="${paper}" stroke-width="3" stroke-linecap="round"/>
      </g>`;
  }

  // clip a spoke to the two circles
  function spoke(m, r0, r1) {
    const dx = m.x - C.x, dy = m.y - C.y, len = Math.hypot(dx, dy), ux = dx / len, uy = dy / len;
    return { x1: C.x + ux * r0, y1: C.y + uy * r0, x2: m.x - ux * r1, y2: m.y - uy * r1 };
  }

  let svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1600 900" width="1600" height="900">`;
  if (night) {
    svg += `<defs><radialGradient id="sky" cx="50%" cy="48%" r="70%"><stop offset="0" stop-color="#16203a"/><stop offset="1" stop-color="#070a14"/></radialGradient></defs>
      <rect width="1600" height="900" fill="url(#sky)"/>`;
    let seed = 7;
    const rnd = () => ((seed = (seed * 16807) % 2147483647) / 2147483647);
    for (let i = 0; i < 90; i++) {
      const x = rnd() * 1600, y = rnd() * 900, r = rnd() < 0.85 ? 1.2 : 2;
      if (Math.hypot(x - C.x, y - C.y) < R + 110) continue;
      svg += `<circle cx="${x.toFixed(1)}" cy="${y.toFixed(1)}" r="${r}" fill="#fff" opacity="${(0.25 + rnd() * 0.5).toFixed(2)}"/>`;
    }
  } else {
    svg += `<rect width="1600" height="900" fill="#ffffff"/>`;
  }
  // the orbit and two quiet ripples around you
  svg += `<circle cx="${C.x}" cy="${C.y}" r="${R}" fill="none" stroke="${faint}" stroke-width="2"/>
    <circle cx="${C.x}" cy="${C.y}" r="168" fill="none" stroke="${accent}" stroke-width="2" opacity=".12"/>`;
  for (const m of machines) {
    const s = spoke(m, 132, 88);
    svg += m.awake
      ? `<line x1="${s.x1}" y1="${s.y1}" x2="${s.x2}" y2="${s.y2}" stroke="${accent}" stroke-width="3" stroke-linecap="round" opacity=".55"/>
         <circle cx="${s.x1 + (s.x2 - s.x1) * 0.55}" cy="${s.y1 + (s.y2 - s.y1) * 0.55}" r="6.5" fill="${accent}"/>`
      : `<line x1="${s.x1}" y1="${s.y1}" x2="${s.x2}" y2="${s.y2}" stroke="${faint}" stroke-width="2.5" stroke-linecap="round" stroke-dasharray="2 10"/>`;
  }
  for (const m of machines) {
    svg += `<g transform="translate(${m.x.toFixed(1)} ${m.y.toFixed(1)})">
      <circle r="80" fill="${m.tint}"/>${m.awake ? `<circle r="80" fill="none" stroke="${accent}" stroke-width="2.5" opacity=".35"/>` : ''}
      ${draw[m.kind](m.awake)}`;
    svg += m.awake
      ? `<g transform="translate(58 -56)"><circle r="19" fill="${ok}"/><path d="M-8 0 L-2.5 6 L8.5 -6" fill="none" stroke="#fff" stroke-width="4.2" stroke-linecap="round" stroke-linejoin="round"/></g>`
      : `<text x="50" y="-50" font-family="Sans" font-weight="700" font-size="24" fill="${ink}" opacity=".45">z</text>
         <text x="66" y="-70" font-family="Sans" font-weight="700" font-size="17" fill="${ink}" opacity=".3">z</text>`;
    svg += `</g>`;
  }
  svg += person();
  // your message: just an @
  svg += `<g transform="translate(${C.x + 118} ${C.y - 128})">
      <path d="M-24 18 L-48 52 L-4 26 Z" fill="${accent}"/>
      <rect x="-42" y="-30" width="84" height="60" rx="30" fill="${accent}"/>
      <text x="0" y="12" text-anchor="middle" font-family="Sans" font-weight="700" font-size="36" fill="#fff">@</text></g>`;
  if (o.caption) {
    svg += `<text x="800" y="842" text-anchor="middle" font-family="Sans" font-weight="700" font-size="34" fill="${ink}" letter-spacing="-.2">${o.caption}</text>`;
  }
  svg += `</svg>`;
  document.body.insertAdjacentHTML('afterbegin', svg);
  document.fonts.ready.then(() => document.body.setAttribute('data-ready', '1'));
})();
