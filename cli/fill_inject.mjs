import { readFile, unlink } from 'node:fs/promises';
import {
  attachNavGuard,
  emit,
  postLoopback,
  readDomOrigin,
  readOrigin,
  readRawURL,
  resolvePage,
  resolveTarget,
  safeVerifyOrigins,
  verifyOrigins,
} from './browser_common.mjs';

let activeCfg = null;
let filled = false;
let submitted = false;
let consumedNonPassword = false;

const shouldWarnRedaction = (cfg) => Boolean((cfg?.allow_non_password || consumedNonPassword) && filled && !submitted);

const fail = (code, cfg) => {
  emit({
    status: 'error',
    origin: cfg?.expected_origin || '',
    selector: cfg?.selector || '',
    submitted: false,
    error_code: code,
    redaction_warning: shouldWarnRedaction(cfg),
  });
  process.exitCode = 1;
};

async function markDocument(target) {
  if (typeof target.evaluate !== 'function') return '';
  const token = '__eu_doc_' + Math.random().toString(36).slice(2) + '_' + Date.now().toString(36);
  try {
    const ok = await target.evaluate((k) => {
      if (typeof window === 'undefined') return false;
      window[k] = true;
      return true;
    }, token);
    return ok ? token : '';
  } catch {
    return '';
  }
}

async function waitForNavigationAfterSubmit(page, target, beforeUrl, beforeNavCount, navState, docToken) {
  const checkNow = async () => {
    if (navState.count > beforeNavCount) return true;
    try {
      const afterUrl = await readRawURL(page);
      if (beforeUrl && afterUrl !== beforeUrl) return true;
    } catch {
      return true;
    }
    if (docToken && typeof target.evaluate === 'function') {
      try {
        const stillSame = await target.evaluate((k) => Boolean(typeof window !== 'undefined' && window[k] === true), docToken);
        if (!stillSame) return true;
      } catch {
        return true;
      }
    }
    return false;
  };
  if (await checkNow()) return true;
  const deadline = Date.now() + 250;
  while (Date.now() < deadline) {
    await new Promise((r) => setTimeout(r, 50));
    if (await checkNow()) return true;
  }
  if (docToken && typeof target.evaluate === 'function') {
    await target.evaluate((k) => {
      try { if (typeof window !== 'undefined') delete window[k]; } catch {}
    }, docToken).catch(() => {});
  }
  return false;
}

async function runPreflight(target, cfg, expectedDomOrigin) {
  return await target.evaluate(
    (arg) => {
      const domOrigin =
        typeof window !== 'undefined' && window.location && typeof window.location.origin === 'string'
          ? window.location.origin.toLowerCase()
          : '';
      if (domOrigin !== arg.expectedOrigin) {
        return { ok: false, errorCode: 'ERR_ORIGIN_MISMATCH' };
      }
      const nodes = Array.from(document.querySelectorAll(arg.selector));
      if (nodes.length === 0) return { ok: false, errorCode: 'ERR_TARGET_NOT_FOUND' };
      if (nodes.length > 1) return { ok: false, errorCode: 'ERR_AMBIGUOUS_TARGET' };
      const el = nodes[0];
      const st = el.isConnected ? window.getComputedStyle(el) : null;
      const visible =
        st && st.display !== 'none' && st.visibility !== 'hidden' && st.visibility !== 'collapse' && el.getClientRects().length > 0;
      if (!visible || el.disabled || el.readOnly) return { ok: false, errorCode: 'ERR_TARGET_NOT_EDITABLE' };
      const tag = (el.tagName || '').toUpperCase();
      const inputType = tag === 'INPUT' ? String(el.type || 'text').toLowerCase() : tag.toLowerCase();
      if (tag === 'INPUT' && inputType === 'password') return { ok: true, elementType: 'password', matchCount: 1 };
      const otpTypes = ['password', 'tel', 'number', 'text'];
      if (
        tag === 'INPUT' &&
        arg.allowOtp &&
        otpTypes.includes(inputType) &&
        String(el.getAttribute('autocomplete') || '').toLowerCase() === 'one-time-code'
      ) {
        return { ok: true, elementType: 'otp', matchCount: 1 };
      }
      if (!arg.allowNonPassword) return { ok: false, errorCode: 'ERR_NON_PASSWORD_TARGET' };
      if (tag !== 'INPUT' && tag !== 'TEXTAREA' && !el.isContentEditable) return { ok: false, errorCode: 'ERR_TARGET_NOT_EDITABLE' };
      return { ok: true, elementType: inputType, matchCount: 1 };
    },
    {
      selector: cfg.selector,
      expectedOrigin: expectedDomOrigin,
      allowNonPassword: Boolean(cfg.allow_non_password),
      allowOtp: Boolean(cfg.allow_otp),
    },
  );
}

function postBridgeConsume(bridgeUrl, nonce, payloadObj) {
  return postLoopback({
    bridgeUrl,
    nonce,
    body: JSON.stringify(payloadObj),
    contentType: 'application/json',
  });
}

function isContextDestroyedError(err) {
  const msg = String(err?.message || err || '');
  return msg.includes('Cannot find context with specified id');
}

async function main() {
  const cfg = JSON.parse(await readFile(new URL('./config.json', import.meta.url), 'utf8'));
  activeCfg = cfg;

  const page = await resolvePage(cfg);
  if (!page) return fail('ERR_SPACE_UNAVAILABLE', cfg);

  const actualOrigin = await readOrigin(page);
  if (!actualOrigin || actualOrigin !== cfg.expected_origin) return fail('ERR_ORIGIN_MISMATCH', cfg);

  const target = await resolveTarget(page, cfg);
  if (!target) return fail('ERR_ORIGIN_MISMATCH', cfg);

  const actualFrameOrigin = cfg.frame_origin ? await readOrigin(target) : '';
  if (cfg.frame_origin && actualFrameOrigin !== cfg.frame_origin) return fail('ERR_ORIGIN_MISMATCH', cfg);

  const navState = { navigated: false, count: 0 };
  const detachNav = attachNavGuard(page, target, () => {
    navState.navigated = true;
    navState.count++;
  });

  try {
    const expectedDomOrigin = cfg.frame_origin || cfg.expected_origin;
    const preflight = await runPreflight(target, cfg, expectedDomOrigin);
    if (!preflight?.ok) return fail(preflight?.errorCode || 'ERR_FILL_FAILED', cfg);
    if (!(await verifyOrigins(page, target, cfg, navState))) return fail('ERR_ORIGIN_MISMATCH', cfg);
    consumedNonPassword = Boolean(cfg.allow_non_password || preflight.elementType !== 'password');

    let nonce = '';
    try {
      nonce = (await readFile(cfg.nonce_file, 'utf8')).trim();
    } finally {
      await unlink(cfg.nonce_file).catch(() => {});
    }
    if (!nonce) return fail('ERR_BRIDGE_REJECTED', cfg);

    const resp = await postBridgeConsume(cfg.bridge_url, nonce, {
      observed_origin: actualOrigin,
      observed_frame_origin: actualFrameOrigin,
      element_type: preflight.elementType,
      match_count: preflight.matchCount,
    });
    nonce = '';
    if (resp.status !== 200) {
      let errCode = 'ERR_BRIDGE_REJECTED';
      try {
        const body = JSON.parse(resp.text);
        if (typeof body?.error_code === 'string') errCode = body.error_code;
      } catch {}
      resp.text = '';
      return fail(errCode, cfg);
    }

    let secretValue = '';
    try {
      secretValue = String(JSON.parse(resp.text)?.value || '');
    } catch {
      return fail('ERR_BRIDGE_REJECTED', cfg);
    } finally {
      resp.text = '';
    }
    if (!secretValue) return fail('ERR_BRIDGE_REJECTED', cfg);

    try {
      // Re-verify page/frame origins and target element immediately before filling to close TOCTOU.
      if (!(await verifyOrigins(page, target, cfg, navState))) return fail('ERR_ORIGIN_MISMATCH', cfg);
      const recheck = await runPreflight(target, cfg, expectedDomOrigin);
      if (!recheck?.ok) return fail(recheck?.errorCode || 'ERR_FILL_FAILED', cfg);
      consumedNonPassword = Boolean(cfg.allow_non_password || recheck.elementType !== 'password');
      if (!(await verifyOrigins(page, target, cfg, navState))) return fail('ERR_ORIGIN_MISMATCH', cfg);

      try {
        await target.fill(cfg.selector, secretValue);
        filled = true;
      } catch (fillErr) {
        if (navState.navigated || isContextDestroyedError(fillErr) || !(await safeVerifyOrigins(page, target, cfg, navState))) {
          return fail('ERR_ORIGIN_MISMATCH', cfg);
        }
        return fail('ERR_FILL_FAILED', cfg);
      }
    } finally {
      secretValue = '';
    }

    // Post-fill origin and nav guard check regardless of whether --submit is configured.
    if (!(await verifyOrigins(page, target, cfg, navState))) return fail('ERR_ORIGIN_MISMATCH', cfg);
    if ((await readDomOrigin(target)) !== expectedDomOrigin) return fail('ERR_ORIGIN_MISMATCH', cfg);

    if (cfg.submit_selector) {
      const beforeUrl = await readRawURL(page);
      const beforeNavCount = navState.count;
      const docToken = await markDocument(target);
      await target.click(cfg.submit_selector);
      submitted = await waitForNavigationAfterSubmit(page, target, beforeUrl, beforeNavCount, navState, docToken);
    }
    emit({
      status: 'filled',
      origin: cfg.expected_origin,
      selector: cfg.selector,
      submitted,
      redaction_warning: shouldWarnRedaction(cfg),
    });
  } finally {
    detachNav();
  }
}

try {
  await main();
} catch {
  emit({
    status: 'error',
    origin: activeCfg?.expected_origin || '',
    selector: activeCfg?.selector || '',
    submitted: false,
    error_code: 'ERR_FILL_FAILED',
    redaction_warning: shouldWarnRedaction(activeCfg),
  });
  process.exitCode = 1;
}
