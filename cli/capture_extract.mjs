import { readFile, unlink } from 'node:fs/promises';
import {
  attachNavGuard,
  emit,
  postLoopback,
  readDomOrigin,
  readOrigin,
  resolvePage,
  verifyOrigins,
} from './browser_common.mjs';

let activeCfg = null;

const fail = (code, cfg) => {
  emit({ status: 'error', mode: cfg?.mode || '', error_code: code });
  process.exitCode = 1;
};

async function extractSelector(page, cfg) {
  return await page.evaluate((args) => {
    if (window.location?.origin?.toLowerCase?.() !== args.expected) return { error: 'ERR_ORIGIN_MISMATCH' };
    const nodes = Array.from(document.querySelectorAll(args.selector));
    if (nodes.length === 0) return { error: 'ERR_TARGET_NOT_FOUND' };
    if (nodes.length !== 1) return { error: 'ERR_AMBIGUOUS_TARGET' };
    const el = nodes[0];
    const style = el.isConnected ? window.getComputedStyle(el) : null;
    const visible = style && style.display !== 'none' && style.visibility !== 'hidden' &&
      style.visibility !== 'collapse' && el.getClientRects().length > 0;
    if (!visible) return { error: 'ERR_TARGET_NOT_READABLE' };
    const tag = (el.tagName || '').toLowerCase();
    const type = (el.getAttribute?.('type') || '').toLowerCase();
    if (tag === 'input' && ['file', 'button', 'submit', 'reset', 'image', 'checkbox', 'radio'].includes(type)) {
      return { error: 'ERR_TARGET_NOT_READABLE' };
    }
    let value = '';
    if ('value' in el && typeof el.value === 'string') value = el.value;
    else value = el.textContent || '';
    if (!value || !value.trim()) return { error: 'ERR_TARGET_NOT_READABLE' };
    if (new TextEncoder().encode(value).length > args.maxBytes) return { error: 'ERR_CAPTURE_TOO_LARGE' };
    return { value };
  }, { selector: cfg.selector, expected: cfg.expected_origin, maxBytes: cfg.max_bytes });
}

async function main() {
  const cfg = JSON.parse(await readFile(new URL('./config.json', import.meta.url), 'utf8'));
  activeCfg = cfg;
  const page = await resolvePage(cfg);
  if (!page || typeof page.on !== 'function') return fail('ERR_SPACE_UNAVAILABLE', cfg);
  if ((await readOrigin(page)) !== cfg.expected_origin) return fail('ERR_ORIGIN_MISMATCH', cfg);
  const navState = { navigated: false, count: 0 };
  const detach = attachNavGuard(page, page, () => {
    navState.navigated = true;
    navState.count++;
  });
  let body = null;
  try {
    let filename = cfg.filename || '';
    if (cfg.mode === 'selector') {
      const extracted = await extractSelector(page, cfg);
      if (extracted?.error) return fail(extracted.error, cfg);
      if (typeof extracted?.value !== 'string') return fail('ERR_CAPTURE_FAILED', cfg);
      body = Buffer.from(extracted.value, 'utf8');
    } else {
      return fail('ERR_CAPTURE_FAILED', cfg);
    }
    if (!(await verifyOrigins(page, page, cfg, navState))) return fail('ERR_ORIGIN_MISMATCH', cfg);
    if ((await readDomOrigin(page)) !== cfg.expected_origin) return fail('ERR_ORIGIN_MISMATCH', cfg);

    let nonce = '';
    try {
      nonce = (await readFile(cfg.nonce_file, 'utf8')).trim();
    } finally {
      await unlink(cfg.nonce_file).catch(() => {});
    }
    if (!nonce) return fail('ERR_CAPTURE_REJECTED', cfg);
    const meta = Buffer.from(JSON.stringify({
      observed_origin: cfg.expected_origin,
      mode: cfg.mode,
      filename,
      match_count: 1,
    }), 'utf8').toString('base64url');
    const resp = await postLoopback({
      bridgeUrl: cfg.bridge_url,
      nonce,
      body,
      contentType: 'application/octet-stream',
      sensitiveBody: true,
      extraHeaders: { 'x-easyget-capture-meta': meta },
    });
    body.fill(0);
    body = null;
    if (resp.status !== 200) {
      // Surface the bridge's own per-direction rejection code (allowlisted)
      // instead of collapsing every failure into the fill code.
      let code = 'ERR_CAPTURE_REJECTED';
      try {
        const parsed = JSON.parse(resp.text);
        if (['ERR_CAPTURE_REJECTED', 'ERR_BRIDGE_REJECTED', 'ERR_CAPTURE_TOO_LARGE', 'ERR_BRIDGE_TIMEOUT', 'ERR_ORIGIN_MISMATCH'].includes(parsed?.error_code)) {
          code = parsed.error_code;
        }
      } catch {}
      return fail(code, cfg);
    }
    emit({ status: 'captured', mode: cfg.mode, filename });
  } catch (err) {
    if (body) body.fill(0);
    if (err?.message === 'too large') return fail('ERR_CAPTURE_TOO_LARGE', cfg);
    return fail('ERR_CAPTURE_FAILED', cfg);
  } finally {
    detach();
  }
}

try {
  await main();
} catch {
  emit({ status: 'error', mode: activeCfg?.mode || '', error_code: 'ERR_CAPTURE_FAILED' });
  process.exitCode = 1;
}
