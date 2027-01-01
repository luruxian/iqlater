import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

const css = readFileSync(new URL('./index.css', import.meta.url), 'utf8');

function block(selector) {
  const start = css.indexOf(`\n${selector} {`);
  assert.notEqual(start, -1, `${selector} is missing`);
  const body = css.slice(css.indexOf('{', start) + 1, css.indexOf('\n}', start));
  return Object.fromEntries([...body.matchAll(/(--[\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]));
}

const light = { ...block(':root'), ...block('.claude') };
const dark = { ...light, ...block('.dark'), ...block('.dark.claude') };

function resolve(tokens, name) {
  const value = tokens[name];
  const ref = /^var\((--[\w-]+)\)$/.exec(value);
  return ref ? resolve(tokens, ref[1]) : value;
}

function luminance(hex) {
  assert.match(hex, /^#[0-9a-f]{6}$/i);
  const [r, g, b] = [1, 3, 5]
    .map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function assertContrast(tokens, fg, bg, min) {
  const [hi, lo] = [luminance(resolve(tokens, fg)), luminance(resolve(tokens, bg))].sort((a, b) => b - a);
  const ratio = (hi + 0.05) / (lo + 0.05);
  assert.ok(ratio >= min, `${fg} on ${bg}: ${ratio.toFixed(2)} < ${min}`);
}

test('only the claude color scheme remains', () => {
  assert.doesNotMatch(css, /^(\.dark)?\.(blue|green|purple|orange|red|black|cream|starry)\s*\{/m);
});

for (const [mode, tokens] of Object.entries({ light, dark })) {
  test(`${mode} text stays readable`, () => {
    for (const bg of ['--background', '--card', '--popover', '--muted', '--accent', '--sidebar']) {
      for (const fg of ['--foreground', '--muted-foreground', '--primary']) assertContrast(tokens, fg, bg, 4.5);
    }
    for (const name of ['--primary', '--secondary', '--accent', '--sidebar-primary', '--sidebar-accent']) {
      assertContrast(tokens, `${name}-foreground`, name, 4.5);
    }
  });

  test(`${mode} charts and metric tiers stay visible`, () => {
    for (const bg of ['--background', '--card']) {
      for (let i = 1; i <= 6; i += 1) assertContrast(tokens, `--chart-${i}`, bg, 3);
      for (const tier of ['red', 'yellow', 'blue', 'green']) assertContrast(tokens, `--metric-tier-${tier}-fg`, bg, 4.5);
    }
  });
}
