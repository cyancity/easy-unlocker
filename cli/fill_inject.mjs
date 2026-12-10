import { readFile, unlink } from 'node:fs/promises';

const emit = (payload) => {
  const line = JSON.stringify(payload);
  typeof globalThis.cliLog === 'function' ? globalThis.cliLog(line) : process.stdout.write(line + '\n');
};

const fail = (code, cfg) => {
  emit({
    status: 'error',
    origin: cfg?.expected_origin || '',
    selector: cfg?.selector || '',
    submitted: false,
    error_code: code,
    redaction_warning: Boolean(cfg?.allow_non_password && !cfg?.submit_selector),
  });
  process.exitCode = 1;
};

async function resolvePage(cfg) {
  if (typeof globalThis.listTaskSpaces === 'function') {
    const spaces = await globalThis.listTaskSpaces();
    const match = Array.isArray(spaces) && spaces.find((s) => String(s?.id) === String(cfg.space_id));
    if (!match || match.ownership !== 'agent') return null;
  }
  const spaceFn = globalThis.getTaskSpace || globalThis.taskSpace;
  if (typeof spaceFn !== 'function') return null;
  const space = await spaceFn(cfg.space_id);
  if (!space || (space.ownership && space.ownership !== 'agent')) return null;
  const label = cfg.page_label || 'p1';
  if (typeof space.page === 'function') return await space.page(label);
  if (typeof space.pages === 'function') {
    const pages = await space.pages();
    return Array.isArray(pages) ? pages.find((p) => p?.label === label) || pages[0] || null : null;
  }
  return null;
}

async function readOrigin(target) {
  const raw = typeof target.url === 'function' ? await target.url() : target.url;
  if (!raw || typeof raw !== 'string') return '';
  try {
    return new URL(raw).origin.toLowerCase();
  } catch {
    return '';
  }
}

async function resolveTarget(page, cfg) {
  if (!cfg.frame_origin) return page;
  if (typeof page.frames !== 'function') return null;
  const matches = [];
  for (const f of await page.frames()) {
    if ((await readOrigin(f)) === cfg.frame_origin) matches.push(f);
  }
  return matches.length === 1 ? matches[0] : null;
}

async function callLocator(target, method, selector, ...rest) {
  try {
    await target[method](selector, ...rest);
  } catch (err) {
    if (!selector.startsWith('@') && !selector.startsWith('loc=')) {
      await target[method]('loc=css:' + selector, ...rest);
      return;
    }
    throw err;
  }
}

async function main() {
  const cfg = JSON.parse(await readFile(new URL('./config.json', import.meta.url), 'utf8'));
  const page = await resolvePage(cfg);
  if (!page) return fail('ERR_SPACE_UNAVAILABLE', cfg);

  const actualOrigin = await readOrigin(page);
  if (!actualOrigin || actualOrigin !== cfg.expected_origin) return fail('ERR_ORIGIN_MISMATCH', cfg);

  const target = await resolveTarget(page, cfg);
  if (!target) return fail('ERR_ORIGIN_MISMATCH', cfg);

  const preflight = await target.evaluate(
    (arg) => {
      const nodes = Array.from(document.querySelectorAll(arg.selector));
      if (nodes.length === 0) return { ok: false, errorCode: 'ERR_TARGET_NOT_FOUND' };
      if (nodes.length > 1) return { ok: false, errorCode: 'ERR_AMBIGUOUS_TARGET' };
      const el = nodes[0];
      const st = el.isConnected ? window.getComputedStyle(el) : null;
      const visible = st && st.display !== 'none' && st.visibility !== 'hidden' && st.visibility !== 'collapse' && el.getClientRects().length > 0;
      if (!visible || el.disabled || el.readOnly) return { ok: false, errorCode: 'ERR_TARGET_NOT_EDITABLE' };
      const tag = (el.tagName || '').toUpperCase();
      const inputType = tag === 'INPUT' ? String(el.type || 'text').toLowerCase() : tag.toLowerCase();
      if (tag === 'INPUT' && inputType === 'password') return { ok: true, elementType: 'password', matchCount: 1 };
      if (tag === 'INPUT' && arg.allowOtp && String(el.getAttribute('autocomplete') || '').toLowerCase() === 'one-time-code') {
        return { ok: true, elementType: 'otp', matchCount: 1 };
      }
      if (!arg.allowNonPassword) return { ok: false, errorCode: 'ERR_NON_PASSWORD_TARGET' };
      if (tag !== 'INPUT' && tag !== 'TEXTAREA' && !el.isContentEditable) return { ok: false, errorCode: 'ERR_TARGET_NOT_EDITABLE' };
      return { ok: true, elementType: inputType, matchCount: 1 };
    },
    { selector: cfg.selector, allowNonPassword: Boolean(cfg.allow_non_password), allowOtp: Boolean(cfg.allow_otp) },
  );
  if (!preflight?.ok) return fail(preflight?.errorCode || 'ERR_FILL_FAILED', cfg);

  let nonce = '';
  try {
    nonce = (await readFile(cfg.nonce_file, 'utf8')).trim();
  } finally {
    await unlink(cfg.nonce_file).catch(() => {});
  }
  if (!nonce) return fail('ERR_BRIDGE_REJECTED', cfg);

  const resp = await fetch(cfg.bridge_url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-EasyGet-Nonce': nonce },
    body: JSON.stringify({ observed_origin: actualOrigin, element_type: preflight.elementType, match_count: preflight.matchCount }),
  });
  nonce = '';
  if (!resp.ok) {
    let errCode = 'ERR_BRIDGE_REJECTED';
    try {
      const body = await resp.json();
      if (typeof body?.error_code === 'string') errCode = body.error_code;
    } catch {}
    return fail(errCode, cfg);
  }

  let secretValue = String((await resp.json())?.value || '');
  if (!secretValue) return fail('ERR_BRIDGE_REJECTED', cfg);
  try {
    await callLocator(target, 'fill', cfg.selector, secretValue);
  } finally {
    secretValue = '';
  }

  let submitted = false;
  if (cfg.submit_selector) {
    await callLocator(target, 'click', cfg.submit_selector);
    submitted = true;
  }
  emit({
    status: 'filled',
    origin: cfg.expected_origin,
    selector: cfg.selector,
    submitted,
    redaction_warning: Boolean(cfg.allow_non_password && !submitted),
  });
}

try {
  await main();
} catch {
  emit({ status: 'error', origin: '', selector: '', submitted: false, error_code: 'ERR_FILL_FAILED', redaction_warning: false });
  process.exitCode = 1;
}
