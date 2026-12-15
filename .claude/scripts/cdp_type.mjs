#!/usr/bin/env node
// cdp_type.mjs: type one line of a `pass` entry into a field of a page in the
// bridge Chrome (CDP on 127.0.0.1:9222), so a secret never passes through the
// agent's tool input or output. Prints only the number of characters typed.
//
// usage: cdp_type.mjs <pass-entry> <line> <url-substring> <css-selector> [--as raw|value|digits|mm|yy|yyyy]
//   --as raw     the line as stored (default)
//   --as value   the text after the first ":" (for "label: value" lines), trimmed
//   --as digits  digits only (card number written with a label or spaces)
//   --as mm / yy / yyyy   month or year from an expiry written as MM/YY or MM/YYYY
// The target may be a page or an out-of-process iframe (a payment gateway's
// card form); the first target whose URL contains <url-substring> is used.
import { execFileSync } from 'node:child_process';

const args = process.argv.slice(2);
let mode = 'raw';
const asIdx = args.indexOf('--as');
if (asIdx >= 0) { mode = args[asIdx + 1]; args.splice(asIdx, 2); }
const [entry, lineArg, urlPart, selector] = args;
if (!entry || !lineArg || !urlPart || !selector) {
  console.error('usage: cdp_type.mjs <pass-entry> <line> <url-substring> <css-selector> [--as raw|value|digits|mm|yy|yyyy]');
  process.exit(2);
}
const fail = (msg) => { console.error(msg); process.exit(1); };

let line;
try {
  const out = execFileSync('pass', ['show', entry], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] });
  line = out.split('\n')[Number(lineArg) - 1];
} catch { fail(`pass entry ${entry} not readable`); }
if (line === undefined || line === '') fail(`line ${lineArg} of ${entry} is empty`);

const afterColon = (s) => (s.includes(':') ? s.slice(s.indexOf(':') + 1) : s).trim();
const expiry = (s) => {
  const m = afterColon(s).match(/(\d{1,2})\s*\/\s*(\d{2,4})/);
  if (!m) fail('expiry not in MM/YY or MM/YYYY form');
  return { mm: m[1].padStart(2, '0'), yyyy: m[2].length === 2 ? '20' + m[2] : m[2] };
};
let value;
switch (mode) {
  case 'raw': value = line; break;
  case 'value': value = afterColon(line); break;
  case 'digits': value = line.replace(/\D/g, ''); break;
  case 'mm': value = expiry(line).mm; break;
  case 'yy': value = expiry(line).yyyy.slice(2); break;
  case 'yyyy': value = expiry(line).yyyy; break;
  default: fail(`unknown --as ${mode}`);
}

let targets;
try { targets = await (await fetch('http://127.0.0.1:9222/json/list')).json(); }
catch { fail('bridge not reachable on 127.0.0.1:9222'); }
const t = targets.find((x) => (x.type === 'page' || x.type === 'iframe') && x.url.includes(urlPart));
if (!t) fail(`no page or iframe with URL containing ${urlPart}`);

const ws = new WebSocket(t.webSocketDebuggerUrl);
let id = 0;
const pending = {};
const send = (method, params = {}) => new Promise((resolve) => {
  const i = ++id; pending[i] = resolve; ws.send(JSON.stringify({ id: i, method, params }));
});
ws.onmessage = (e) => { const m = JSON.parse(e.data); if (m.id && pending[m.id]) pending[m.id](m); };
await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = () => reject(new Error('ws')); })
  .catch(() => fail('could not attach to the target'));

const sel = JSON.stringify(selector);
const r = await send('Runtime.evaluate', {
  expression: `(() => { const el = document.querySelector(${sel}); if (!el) return 'missing';
    el.focus(); if (el.select) el.select(); return 'ok'; })()`,
  returnByValue: true,
});
const state = r.result?.result?.value;
if (state !== 'ok') { ws.close(); fail(`selector ${selector}: ${state ?? 'evaluate failed'}`); }
await send('Input.insertText', { text: value });
ws.close();
console.log(`typed ${value.length} chars`);
