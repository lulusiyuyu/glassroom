# Vision figures

16:9 slides (1600×900) about what glassroom is for, written as plain HTML so they stay sharp in PNG and in PDF. None of them names the product.

| File | Theme | Story |
|---|---|---|
| `1-relay.html`, `1-relay-light.html` | dark, light | every agent, every machine, one room: a relay in the middle, five machines on five networks |
| `2-company.html` | light | one person, a whole company: five roles on duty overnight |
| `3-anywhere.html` | dark | four moments, four places, one message each |
| `4-chat.html` | light | one message hands out three jobs; the agents report back in #launch |
| `5-orbit.html`, `5-orbit-words.html`, `5-orbit-night.html` | light, light with one line, night | you in the middle, five machines on an orbit; the ones your @ reaches wake and answer ✓, the rest sleep. No words needed |

`base.css` holds the two themes and the card styles; `kit.js` holds the icon set and draws the wires (`data-wire="id"` on an element connects it to `#id`), then sets `body[data-ready="1"]`. The orbit figures are drawn by `orbit.js` alone (options in `window.ORBIT`).

To render, open each file in headless Chromium at 1600×900, wait for `body[data-ready="1"]`, take a screenshot at device scale 2 for PNG, and print with `width: 1600px, height: 900px, printBackground: true` for PDF.

Fonts in `fonts/` are under the SIL Open Font License (see the `OFL-*.txt` files): Atkinson Hyperlegible Next, Gloock, Courier Prime.
