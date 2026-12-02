// @ts-nocheck -- plain browser JS served as-is by the core
// pve-page: the Proxmox VE connections of this system (list, remove) and,
// inside the "Gerät hinzufügen" dialog, the fields that add one
// (pve-add-page). The plugin validates everything again. DOM is built with
// createElement/textContent only; the token secret is only ever sent to the
// plugin's add action and cleared afterwards.
const PLUGIN_ID = 'proxmox';
const REFRESH_MS = 5000;

// --- texts ---------------------------------------------------------------------
// Inside the sandbox frame of market plugins the page has an opaque origin: it
// cannot fetch /api and cannot submit forms. Texts therefore come from
// window.smarthome.t (the bridge knows the plugin's translations); only
// outside the sandbox the config-schema endpoint is the fallback.

let texts = {};

async function loadTexts() {
  if (window.origin === 'null') return; // sandboxed: no fetch of /api possible
  try {
    const res = await fetch(`/api/v1/admin/plugins/${PLUGIN_ID}/config-schema`, { credentials: 'same-origin' });
    if (!res.ok) return;
    const tr = (await res.json()).translations || {};
    const lang = (document.documentElement.lang || 'de').slice(0, 2);
    texts = { ...(tr.de || {}), ...(tr[lang] || {}) };
  } catch {
    texts = {};
  }
}

/** The text for key, or undefined if neither the bridge nor the fallback knows it. */
function lookup(key) {
  const t = window.smarthome && window.smarthome.t;
  if (typeof t === 'function') {
    const v = t(key);
    if (typeof v === 'string' && v !== '' && v !== key) return v;
  }
  return texts[key];
}

function tr(key, params) {
  let msg = lookup(key);
  if (msg === undefined) msg = key;
  if (params) msg = msg.replace(/\{(\w+)\}/g, (whole, name) => (name in params ? String(params[name]) : whole));
  return msg;
}

const call = (action, payload) => window.smarthome.pluginAction(PLUGIN_ID, action, payload || {});

/** The plugin's own error code ("plugin_duplicate" -> "duplicate"). */
function errorCode(e) {
  const code = e && e.code ? String(e.code) : '';
  return code.startsWith('plugin_') ? code.slice('plugin_'.length) : code;
}

function errorText(e) {
  const code = errorCode(e);
  const known = code ? lookup(`proxmox.err.${code}`) : undefined;
  if (known !== undefined) return known;
  return e && e.message ? e.message : String(e);
}

// --- validation, the same rules as the Go code (the plugin stays authoritative)

export const TOKEN_ID = /^[^@!\s:=/]{1,64}@[A-Za-z0-9._-]{1,64}![A-Za-z0-9._-]{1,64}$/;

/** Error text per field name for the form values (empty object: valid). */
export function validate(v) {
  const errors = {};
  const url = v.url.trim();
  if (url === '' || url.length > 300 || /\s/.test(url)) errors.url = tr('proxmox.val.url');
  if (!TOKEN_ID.test(v.token_id.trim())) errors.token_id = tr('proxmox.val.token_id');
  const secret = v.secret.trim();
  if (secret === '' || secret.length > 200 || /\s/.test(secret)) errors.secret = tr('proxmox.val.secret');
  const name = v.name.trim();
  if ([...name].length > 64) errors.name = tr('proxmox.val.name_long');
  else if (/[\u0000-\u001f\u007f-\u009f]/.test(name)) errors.name = tr('proxmox.val.name_control');
  return errors;
}

// --- DOM -----------------------------------------------------------------------

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  Object.assign(node, props);
  node.append(...children);
  return node;
}

function button(label, onClick, className = '') {
  const b = el('button', { type: 'button', textContent: label, className });
  b.addEventListener('click', onClick);
  return b;
}

const style = `
  :host { display: block; padding: 1rem; font-family: inherit; }
  h2 { margin: 0 0 .75rem; font-size: 1.25rem; }
  h3 { margin: 1rem 0 .5rem; font-size: 1rem; }

  section { border: 1px solid var(--color-border, #8884); border-radius: .5rem; padding: .75rem; margin-block: .75rem; }
  .row { display: flex; flex-wrap: wrap; gap: .5rem; align-items: center; }
  .meta { color: var(--color-text-muted, #888); font-size: .85rem; }
  .error { color: var(--color-problem, #c00); }
  .ok { color: var(--color-accent, #080); }
  .notice { border: 1px solid var(--color-warn, #b80); border-radius: .5rem; padding: .6rem .75rem; background: color-mix(in srgb, var(--color-warn, #b80) 15%, transparent); }
  .table-wrap { overflow-x: auto; }
  table { border-collapse: collapse; width: 100%; }
  th, td { text-align: left; padding: .35rem .6rem; border-bottom: 1px solid var(--color-border, #8883); white-space: nowrap; }
  td.actions { display: flex; gap: .5rem; align-items: center; }
  details { margin-block: .75rem; }
  code { font-family: ui-monospace, monospace; word-break: break-all; }
  .cert { margin-block: .75rem; }
  label.check { display: flex; gap: .5rem; align-items: center; margin-block: .6rem; }
  input[type="checkbox"] { min-height: auto; }
  summary { cursor: pointer; font-weight: 600; margin-bottom: .5rem; }
  label.field { display: grid; gap: .35rem; margin-block: .6rem; max-width: 28rem; }
  /* Same look as the app's controls: the theme tokens reach into the shadow DOM. */
  input, select {
    font: inherit; padding: var(--space-2, .5rem) var(--space-3, .75rem); min-height: var(--control-height, 2.5rem); box-sizing: border-box;
    border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit); max-width: 100%;
  }
  input[aria-invalid="true"] { border-color: var(--color-problem, #c00); }
  input:focus-visible, select:focus-visible { outline: 2px solid var(--color-accent, #0c625c); outline-offset: 1px; }
  button {
    font: inherit; font-weight: 600; cursor: pointer; padding: var(--space-1, .25rem) var(--space-3, .75rem); min-height: 2rem;
    border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit);
  }
  button:hover:not(:disabled) { border-color: color-mix(in srgb, var(--color-text, #000) 30%, var(--color-border, #8884)); }
  button:focus-visible { outline: 2px solid var(--color-accent, #0c625c); outline-offset: 2px; }
  button:disabled { opacity: .55; cursor: default; }
  button.primary, button.danger { min-height: var(--control-height, 2.5rem); padding-inline: var(--space-4, 1rem); border-color: transparent; }
  button.primary { background: var(--color-accent, #0c625c); color: var(--color-accent-text, #fff); }
  button.danger { background: var(--color-problem, #c0392b); color: #fff; }
`;

/** Connections sorted by name (case-insensitive, natural numbers), then address. */
function sortedByName(list) {
  const collator = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true });
  return [...list].sort((a, b) => collator.compare(a.name, b.name) || collator.compare(a.url, b.url));
}

function messageNodes(message) {
  if (!message) return [];
  return [el('p', { className: message.kind, role: message.kind === 'error' ? 'alert' : 'status', textContent: message.text })];
}

class PveConnectionsPage extends HTMLElement {
  data = null; // {clusters}
  message = null; // {kind: 'error' | 'ok', text}
  confirmID = null; // connection waiting for the removal confirmation

  async connectedCallback() {
    this.attachShadow({ mode: 'open' });
    await loadTexts();
    await this.refresh();
    this.timer = setInterval(() => this.refresh(true), REFRESH_MS);
  }

  disconnectedCallback() {
    clearInterval(this.timer);
  }

  async refresh(quiet = false) {
    try {
      this.data = await call('list');
      if (!quiet) this.message = this.message && this.message.kind === 'ok' ? this.message : null;
    } catch (e) {
      if (!quiet) this.message = { kind: 'error', text: `${tr('proxmox.ui.error')}: ${errorText(e)}` };
    }
    this.render();
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    if (this.data) parts.push(this.table(sortedByName(this.data.clusters)));
    parts.push(el('p', {}, button(tr('proxmox.ui.refresh'), () => this.refresh())));
    this.shadowRoot.replaceChildren(...parts);
  }

  statusCell(c) {
    if (c.status === 'error') {
      const code = c.error ? lookup(`proxmox.err.${c.error}`) : undefined;
      return el('td', { className: 'error', textContent: tr('proxmox.ui.status.error', { error: code === undefined ? c.error : code }) });
    }
    if (c.status === 'pending') return el('td', { className: 'meta', textContent: tr('proxmox.ui.status.pending') });
    const kids = [el('span', { className: 'ok', textContent: tr('proxmox.ui.status.ok') })];
    if (c.nodes === 0) kids.push(el('div', { className: 'notice', textContent: tr('proxmox.ui.no_resources') }));
    return el('td', {}, ...kids);
  }

  table(list) {
    if (list.length === 0) return el('p', { className: 'meta', textContent: tr('proxmox.ui.empty') });
    const th = (k) => el('th', { textContent: tr(k) });
    const rows = list.map((c) => {
      const cert = c.pinned ? tr('proxmox.ui.cert.pinned', { fingerprint: c.fingerprint.slice(0, 23) + '…' }) : tr('proxmox.ui.cert.verified');
      return el('tr', {}, el('td', { textContent: c.name }), el('td', { textContent: c.url }), el('td', { textContent: c.token_id }),
        el('td', { textContent: cert }), this.statusCell(c),
        el('td', { textContent: tr('proxmox.ui.counts', { nodes: c.nodes, guests: c.guests, storages: c.storages }) }),
        el('td', { className: 'actions' }, ...this.actionsOf(c)));
    });
    return el('div', { className: 'table-wrap' }, el('table', {},
      el('thead', {}, el('tr', {}, th('proxmox.ui.col.name'), th('proxmox.ui.col.url'), th('proxmox.ui.col.token'),
        th('proxmox.ui.col.cert'), th('proxmox.ui.col.status'), th('proxmox.ui.col.counts'), el('th'))),
      el('tbody', {}, ...rows)));
  }

  actionsOf(c) {
    if (this.confirmID === c.id) {
      return [el('span', { textContent: tr('proxmox.ui.remove_confirm', { name: c.name }) }),
        button(tr('proxmox.ui.remove_yes'), () => this.remove(c), 'danger'),
        button(tr('proxmox.ui.remove_no'), () => { this.confirmID = null; this.render(); })];
    }
    return [button(tr('proxmox.ui.remove'), () => { this.confirmID = c.id; this.render(); })];
  }

  async remove(c) {
    this.confirmID = null;
    this.message = null;
    try {
      await call('remove', { id: c.id });
      this.message = { kind: 'ok', text: tr('proxmox.ui.removed', { name: c.name }) };
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    await this.refresh(true);
  }
}

if (!customElements.get('pve-page')) customElements.define('pve-page', PveConnectionsPage);

const emptyValues = () => ({ url: '', token_id: '', secret: '', name: '' });

/**
 * The "Gerät hinzufügen" dialog: address, token ID and secret. The
 * certificate of the server is read first; a self-signed one has to be
 * trusted explicitly (the plugin then pins its fingerprint). No <form>: the
 * sandbox frame does not allow submitting, so the button and Enter call
 * submit() directly.
 */
class PveAddPage extends HTMLElement {
  values = emptyValues();
  shown = {}; // errors shown (after the first change of a field or a click)
  busy = false;
  message = null;
  detailsOpen = false;
  cert = null; // result of the probe for the current address
  trust = false; // the administrator trusts the shown fingerprint
  inputs = {};

  async connectedCallback() {
    this.attachShadow({ mode: 'open' });
    await loadTexts();
    this.render();
  }

  field(name, labelKey, props = {}) {
    const id = `f-${name}`;
    const input = el('input', { id, type: 'text', value: this.values[name], autocomplete: 'off', spellcheck: false, ...props });
    input.disabled = this.busy;
    this.inputs[name] = input;
    const err = this.shown[name];
    if (err) input.setAttribute('aria-invalid', 'true');
    const kids = [el('span', { className: 'meta', textContent: tr(labelKey) }), input];
    if (err) kids.push(el('span', { className: 'error', role: 'alert', textContent: err }));
    input.addEventListener('input', () => {
      this.values[name] = input.value;
      if (name === 'url' && this.cert) {
        // A different address needs a new look at the certificate.
        this.cert = null;
        this.trust = false;
        this.render();
        const again = this.inputs.url;
        again.focus();
        again.setSelectionRange(again.value.length, again.value.length);
        return;
      }
      // Live: update this field's message without rebuilding (keeps the focus).
      const msg = validate(this.values)[name];
      this.shown[name] = msg;
      if (msg) input.setAttribute('aria-invalid', 'true');
      else input.removeAttribute('aria-invalid');
      let note = input.parentNode.querySelector('.error');
      if (msg) {
        if (!note) { note = el('span', { className: 'error', role: 'alert' }); input.parentNode.append(note); }
        note.textContent = msg;
      } else if (note) note.remove();
    });
    input.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter') { ev.preventDefault(); this.submit(); }
    });
    return el('label', { className: 'field', htmlFor: id }, ...kids);
  }

  certNodes() {
    const c = this.cert && this.cert.certificate;
    if (!c) return [];
    if (c.trusted) return [el('p', { className: 'ok', textContent: tr('proxmox.add.cert_trusted') })];
    const check = el('input', { type: 'checkbox', id: 'f-trust', checked: this.trust });
    check.disabled = this.busy;
    check.addEventListener('change', () => { this.trust = check.checked; });
    return [el('div', { className: 'notice cert' },
      el('p', { textContent: tr('proxmox.add.cert_untrusted') }),
      el('p', {}, el('span', { className: 'meta', textContent: `${tr('proxmox.add.cert_fingerprint')}: ` }), el('code', { textContent: c.fingerprint })),
      el('p', { className: 'meta', textContent: `${tr('proxmox.add.cert_subject')}: ${c.subject} · ${tr('proxmox.add.cert_expires')}: ${c.not_after.slice(0, 10)}` }),
      el('label', { className: 'check', htmlFor: 'f-trust' }, check, el('span', { textContent: tr('proxmox.add.trust') })))];
  }

  render() {
    const details = el('details', { open: this.detailsOpen },
      el('summary', { textContent: tr('proxmox.add.more') }),
      this.field('name', 'proxmox.add.name', { maxLength: 200 }));
    details.addEventListener('toggle', () => { this.detailsOpen = details.open; });
    const submit = button(tr(this.busy ? 'proxmox.add.busy' : 'proxmox.add.submit'), () => this.submit(), 'primary');
    submit.disabled = this.busy;
    this.shadowRoot.replaceChildren(el('style', { textContent: style }), ...messageNodes(this.message),
      el('p', { className: 'meta', textContent: tr('proxmox.add.intro') }),
      this.field('url', 'proxmox.add.url', { placeholder: 'https://pve.local:8006' }),
      ...this.certNodes(),
      this.field('token_id', 'proxmox.add.token_id', { placeholder: 'homesphere@pve!readonly' }),
      this.field('secret', 'proxmox.add.secret', { type: 'password', autocomplete: 'off' }),
      details, el('div', { className: 'row' }, submit));
  }

  async submit() {
    if (this.busy) return;
    this.message = null;
    this.shown = validate(this.values);
    if (Object.keys(this.shown).length > 0) {
      if (this.shown.name) this.detailsOpen = true;
      this.message = { kind: 'error', text: tr('proxmox.add.fix') };
      this.render();
      return;
    }
    this.busy = true;
    this.render();
    try {
      if (!this.cert) {
        this.cert = await call('probe', { url: this.values.url.trim() });
        if (!this.cert.certificate.trusted) {
          // Stop here: the administrator has to look at the fingerprint first.
          this.busy = false;
          this.render();
          return;
        }
      }
      const c = this.cert.certificate;
      if (!c.trusted && !this.trust) {
        this.message = { kind: 'error', text: tr('proxmox.add.trust_needed') };
        this.busy = false;
        this.render();
        return;
      }
      const v = this.values;
      const added = await call('add', {
        url: this.cert.url, token_id: v.token_id.trim(), secret: v.secret.trim(),
        fingerprint: c.trusted ? '' : c.fingerprint, name: v.name.trim()
      });
      this.message = { kind: 'ok', text: tr('proxmox.add.success', { name: added.name }) };
      this.values = emptyValues();
      this.shown = {};
      this.cert = null;
      this.trust = false;
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.busy = false;
    this.render();
  }
}

if (!customElements.get('pve-add-page')) customElements.define('pve-add-page', PveAddPage);
