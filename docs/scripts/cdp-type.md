# `cdp_type.mjs` — type a `pass` secret into a browser field

Types one line of a `pass` entry into a field of a page open in the bridge Chrome (the owner's laptop Chrome, reached over CDP on `127.0.0.1:9222`, see [ginarr-browser-remote](../skills/ginarr-browser-remote.md)). The value goes from `pass` straight into the page: it never appears in the agent's tool input or output, so it stays out of the chat log, which has no filter for card numbers or site passwords. Use it for every login password and card field; the `chrome` MCP `fill` tool is for non-secret values only.

## Source

- Script: [`.claude/scripts/cdp_type.mjs`](../../.claude/scripts/cdp_type.mjs). Plain Node 22 (global `fetch` and `WebSocket`), no packages.

## Usage

```bash
.claude/scripts/cdp_type.mjs <pass-entry> <line> <url-substring> <css-selector> [--as MODE]

.claude/scripts/cdp_type.mjs sites/example-isp 2 example.com/account 'input[type=password]'
.claude/scripts/cdp_type.mjs cards/main 1 <gateway-host> 'input[name=pan]' --as digits
```

- `<line>` counts from 1. `--as`: `raw` (default), `value` (text after the first `:`), `digits`, `mm` / `yy` / `yyyy` (from an expiry written `MM/YY` or `MM/YYYY`).
- The target is the first page **or out-of-process iframe** whose URL contains `<url-substring>`: card forms of payment gateways usually sit in a cross-origin iframe, which CDP lists as its own target.
- The script focuses the element, selects its content and inserts the text with `Input.insertText`. It prints `typed N chars` and nothing else; errors (no bridge, no target, no element, empty line) go to stderr with exit 1.

## Entry layout

| Entry | Lines |
|---|---|
| `sites/<name>` | 1 login (email), 2 password, 3 a login URL |
| `cards/<name>` | 1 number (with a label), 2 expiry `MM/YYYY`, 3 CVC (with a label) |

The owner fills them himself (`pass insert -m`); never print them, `pass show` output lands in the log. To check an entry, print only lengths or shapes.

## Rules

Used only in a session the owner is present for, with the bridge he raised himself. Paying with a card follows a written procedure page in the vault: Ginarr pays only on the owner's explicit go-ahead for a named bill, states the sum first, and the owner confirms 3-D Secure on his phone.
