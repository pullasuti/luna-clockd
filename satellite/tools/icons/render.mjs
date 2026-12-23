// render.mjs: renders the home-screen icons (internal/web/ui/icons/) from the page's
// favicon.svg with @resvg/resvg-js, which is installed outside the repo:
//   cd satellite && npm i --prefix "$TMPDIR/icons" @resvg/resvg-js && node tools/icons/render.mjs "$TMPDIR/icons"
// The manifest (internal/web/manifest.go) names the files and sizes; its tests decode them.
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const scratch = process.argv[2];
if (!scratch) {
  console.error('usage: node tools/icons/render.mjs <dir with node_modules/@resvg/resvg-js>');
  process.exit(2);
}
const { Resvg } = createRequire(join(scratch, 'package.json'))('@resvg/resvg-js');

const ui = join(dirname(fileURLToPath(import.meta.url)), '../../internal/web/ui');
const favicon = readFileSync(join(ui, 'favicon.svg'), 'utf8');
// the artwork is everything inside the favicon's <svg>; the safe-zone numbers below
// hold for its 64 x 64 viewBox (the body spans x 2-62, y 10-54, corner radius 16)
if (!/viewBox="0 0 64 64"/.test(favicon)) throw new Error('favicon.svg: expected viewBox 0 0 64 64');
const art = favicon.replace(/^[\s\S]*?<svg[^>]*>/, '').replace(/<\/svg>\s*$/, '');

// A full-bleed icon (the maskable one, and the one iOS shows: it paints the
// transparency of a plain render black and cuts its own rounded corners): the
// artwork at 80 % on the default dark theme's page colour (--bg in index.html).
// The artwork's farthest point from the centre is a rounded corner of the body,
// 31.2 of the 32 units; at 0.8 that is 25.0, inside the circle of 25.6 units
// (80 % of the icon) a launcher's mask may cut.
const BG = '#14161a';
const SAFE = 0.8;
const framed = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
<rect width="64" height="64" fill="${BG}"/>
<g transform="translate(32 32) scale(${SAFE}) translate(-32 -32)">${art}</g>
</svg>`;

// "any": the plain artwork (transparent around it), as the favicon shows it
const out = join(ui, 'icons');
mkdirSync(out, { recursive: true });
for (const [name, svg, size] of [
  ['icon-192.png', favicon, 192],
  ['icon-512.png', favicon, 512],
  ['icon-maskable-512.png', framed, 512],
  ['apple-touch-icon.png', framed, 180],
]) {
  const png = new Resvg(svg, { fitTo: { mode: 'width', value: size } }).render().asPng();
  writeFileSync(join(out, name), png);
  console.log(`${name}: ${size}x${size}, ${png.length} bytes`);
}
