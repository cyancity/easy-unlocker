import http from 'node:http';

export const emit = (payload) => {
  const line = JSON.stringify(payload);
  typeof globalThis.cliLog === 'function' ? globalThis.cliLog(line) : process.stdout.write(line + '\n');
};

export async function resolvePage(cfg) {
  let ownershipVerified = false;
  if (typeof globalThis.listTaskSpaces === 'function') {
    const spaces = await globalThis.listTaskSpaces();
    const match = Array.isArray(spaces) && spaces.find((s) => String(s?.id) === String(cfg.space_id));
    if (!match || match.ownership !== 'agent') return null;
    ownershipVerified = true;
  }
  const spaceFn = globalThis.getTaskSpace || globalThis.taskSpace;
  if (typeof spaceFn !== 'function') return null;
  const space = await spaceFn(cfg.space_id);
  if (!space) return null;
  if (space.ownership !== undefined) {
    if (space.ownership !== 'agent') return null;
    ownershipVerified = true;
  }
  if (!ownershipVerified) return null;

  const label = cfg.page_label || 'p1';
  if (typeof space.page === 'function') {
    try {
      return (await space.page(label)) || null;
    } catch {
      return null;
    }
  }
  if (typeof space.pages === 'function') {
    const pages = await space.pages();
    if (!Array.isArray(pages)) return null;
    return pages.find((p) => p?.label === label) || null;
  }
  return null;
}

export async function readRawURL(target) {
  const raw = typeof target.url === 'function' ? await target.url() : target.url;
  return typeof raw === 'string' ? raw : '';
}

export async function readOrigin(target) {
  const raw = await readRawURL(target);
  if (!raw) return '';
  try {
    return new URL(raw).origin.toLowerCase();
  } catch {
    return '';
  }
}

export async function readDomOrigin(target) {
  if (typeof target.evaluate !== 'function') return '';
  try {
    const origin = await target.evaluate(() =>
      typeof window !== 'undefined' && window.location && typeof window.location.origin === 'string'
        ? window.location.origin.toLowerCase()
        : '',
    );
    return typeof origin === 'string' ? origin : '';
  } catch {
    return '';
  }
}

export async function resolveTarget(page, cfg) {
  if (!cfg.frame_origin) return page;
  if (typeof page.frames !== 'function') return null;
  const matches = [];
  for (const f of await page.frames()) {
    if ((await readOrigin(f)) === cfg.frame_origin) matches.push(f);
  }
  return matches.length === 1 ? matches[0] : null;
}

export function attachNavGuard(page, target, onNav) {
  const cleanups = [];
  const detach = () => {
    while (cleanups.length > 0) {
      const fn = cleanups.pop();
      try { fn(); } catch {}
    }
  };
  const shouldTrip = (frame) => {
    if (!frame) return true;
    if (frame === target || frame === page) return true;
    if (typeof page?.mainFrame === 'function') {
      try {
        return frame === page.mainFrame();
      } catch {
        return true;
      }
    }
    if (typeof frame.parentFrame === 'function') {
      try {
        return frame.parentFrame() === null;
      } catch {
        return true;
      }
    }
    return target === page;
  };
  const handler = (frame) => {
    if (shouldTrip(frame)) onNav(frame);
  };
  const register = (obj) => {
    if (!obj || typeof obj.on !== 'function') return;
    for (const ev of ['framenavigated', 'navigated']) {
      try {
        obj.on(ev, handler);
        cleanups.push(() => {
          if (typeof obj.off === 'function') obj.off(ev, handler);
          else if (typeof obj.removeListener === 'function') obj.removeListener(ev, handler);
        });
      } catch (err) {
        detach();
        throw err;
      }
    }
  };
  register(page);
  if (target && target !== page) register(target);
  return detach;
}

export async function verifyOrigins(page, target, cfg, navState) {
  if (navState.navigated) return false;
  const currentPageOrigin = await readOrigin(page);
  if (!currentPageOrigin || currentPageOrigin !== cfg.expected_origin) return false;
  if (cfg.frame_origin) {
    const currentFrameOrigin = await readOrigin(target);
    if (!currentFrameOrigin || currentFrameOrigin !== cfg.frame_origin) return false;
  }
  return !navState.navigated;
}

export async function safeVerifyOrigins(page, target, cfg, navState) {
  try {
    return await verifyOrigins(page, target, cfg, navState);
  } catch {
    return false;
  }
}


// postLoopback is intentionally node:http-based: global fetch/undici may honor
// proxy environment variables, while this bridge must only ever reach 127.0.0.1.
//
// Body ownership contract: non-secret metadata may be a string. A sensitive
// body (capture plaintext) must set sensitiveBody and pass a caller-owned
// Buffer; strings are rejected because they cannot be zeroized. This helper
// synchronously copies the input into an internal Buffer and zeroizes that
// copy when the request settles. The caller still owns and must zeroize the
// original Buffer after the returned promise resolves or rejects. Note the
// internal copy is cleared at settle time, so body integrity after settle is
// not guaranteed (a bridge that rejects early may settle before every byte
// was written); the server must validate whatever it received.
export function postLoopback({ bridgeUrl, nonce, body, contentType, extraHeaders = {}, sensitiveBody = false }) {
  return new Promise((resolve, reject) => {
    const u = new URL(bridgeUrl);
    const port = Number(u.port);
    if (u.protocol !== 'http:' || u.hostname !== '127.0.0.1' || !u.port || !Number.isInteger(port) || port <= 0 || port > 65535) {
      reject(new Error('non-loopback bridge'));
      return;
    }
    if (sensitiveBody && !Buffer.isBuffer(body)) {
      reject(new Error('sensitive bridge body must be a zeroizable Buffer'));
      return;
    }
    const callerOwnedBuffer = Buffer.isBuffer(body);
    const source = callerOwnedBuffer ? body : Buffer.from(String(body), 'utf8');
    const payload = Buffer.alloc(source.length);
    source.copy(payload);
    const chunks = [];
    let settled = false;
    const zeroChunks = () => {
      for (const c of chunks) {
        if (Buffer.isBuffer(c)) c.fill(0);
      }
      chunks.length = 0;
    };
    const zeroRequestBodies = () => {
      payload.fill(0);
      if (!callerOwnedBuffer) source.fill(0);
    };
    const settleReject = (err) => {
      if (settled) return;
      settled = true;
      zeroRequestBodies();
      zeroChunks();
      reject(err);
    };
    const settleResolve = (value) => {
      if (settled) return;
      settled = true;
      zeroRequestBodies();
      zeroChunks();
      resolve(value);
    };
    let req;
    try {
      req = http.request(
        {
          hostname: '127.0.0.1',
          port,
          path: u.pathname,
          method: 'POST',
          agent: false,
          headers: {
            Host: `127.0.0.1:${u.port}`,
            'Content-Type': contentType,
            'Content-Length': payload.length,
            'X-EasyGet-Nonce': nonce,
            ...extraHeaders,
          },
        },
        (res) => {
          res.on('data', (c) => chunks.push(Buffer.isBuffer(c) ? c : Buffer.from(c)));
          res.on('error', settleReject);
          res.on('close', () => {
            if (!settled) settleReject(new Error('bridge response closed before completion'));
          });
          res.on('end', () => {
            const raw = Buffer.concat(chunks);
            let text = '';
            try {
              text = raw.toString('utf8');
            } finally {
              raw.fill(0);
            }
            settleResolve({ status: res.statusCode || 0, text });
          });
        },
      );
    } catch (err) {
      settleReject(err);
      return;
    }
    req.on('error', settleReject);
    try {
      req.write(payload);
      req.end();
    } catch (err) {
      settleReject(err);
    }
  });
}
