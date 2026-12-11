import assert from "node:assert/strict";
import test from "node:test";
import { handleVault, handleVaultIntakeKey, intakeKeyGet, intakeKeyPut, vaultGet, vaultPut } from "./vault.ts";

class SerializedStorage {
  map = new Map();
  txChain = Promise.resolve();

  ops() {
    const pause = () => new Promise((r) => setTimeout(r, 2));
    return {
      get: async (k) => {
        await pause();
        const v = this.map.get(k);
        return v === undefined ? undefined : structuredClone(v);
      },
      put: async (k, v) => {
        await pause();
        this.map.set(k, structuredClone(v));
      },
      delete: async (k) => this.map.delete(k),
      list: async () => new Map(this.map),
    };
  }

  get(k) {
    return this.ops().get(k);
  }
  put(k, v) {
    return this.ops().put(k, v);
  }
  delete(k) {
    return this.ops().delete(k);
  }
  list() {
    return this.ops().list();
  }
  transaction(closure) {
    const run = this.txChain.then(() => closure(this.ops()));
    this.txChain = run.then(
      () => undefined,
      () => undefined,
    );
    return run;
  }
}

function deps(storage, tenantFor = { approver: "t1", approverB: "t2" }) {
  return {
    requireApproverTenant: async (request) => {
      const token = (request.headers.get("authorization") ?? "").replace(/^Bearer /, "");
      return tenantFor[token] ?? null;
    },
    requireDevice: async (request) => {
      const token = (request.headers.get("authorization") ?? "").replace(/^Bearer /, "");
      const tenant = tenantFor[token] ?? (token === "requester" ? "t1" : undefined);
      return tenant ? { tenant, role: token === "requester" ? "requester" : "approver" } : null;
    },
    callDo: async (path, body) => {
      if (path === "/vault-get") return await vaultGet(storage, body.tenant);
      if (path === "/vault-put") return await vaultPut(storage, body.tenant, body.blob, body.wrap, body.expectedRev);
      if (path === "/intake-key-get") return await intakeKeyGet(storage, body.tenant);
      if (path === "/intake-key-put") return await intakeKeyPut(storage, body.tenant, body.intakePub, body.replace);
      throw new Error(`unexpected DO path ${path}`);
    },
    readJsonLimit: async (request, allowed, maxBytes) => {
      const text = await request.text();
      if (text.length > maxBytes) return null;
      const body = JSON.parse(text);
      for (const key of Object.keys(body)) if (!allowed.includes(key)) return null;
      return body;
    },
  };
}

function req(method, token, { body, query = "" } = {}) {
  return new Request(`https://broker.test/v1/vault${query}`, {
    method,
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}

async function call(storage, method, token, opts) {
  const response = await handleVault(req(method, token, opts), deps(storage));
  const text = await response.text();
  return { status: response.status, body: text === "" ? null : JSON.parse(text) };
}

test("legacy client without expected_rev keeps last-write-wins and gets rev", async () => {
  const storage = new SerializedStorage();
  assert.equal((await call(storage, "GET", "approver")).status, 404);
  for (const [i, blob] of ["one", "two"].entries()) {
    const put = await call(storage, "POST", "approver", { body: { blob, wrap: "w" } });
    assert.equal(put.status, 200);
    assert.equal(put.body.status, "ok");
    assert.equal(put.body.rev, i + 1);
    assert.match(put.body.updated_at, /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$/);
  }
  const got = await call(storage, "GET", "approver");
  assert.equal(got.status, 200);
  assert.equal(got.body.blob, "two");
  assert.equal(got.body.wrap, "w");
  assert.equal(got.body.rev, 2);
});

test("expected_rev rejects stale writers with 409 and current rev", async () => {
  const storage = new SerializedStorage();
  assert.deepEqual(await call(storage, "POST", "approver", { body: { blob: "a", expected_rev: 1 } }), {
    status: 409,
    body: { status: "conflict", message: "vault changed since expected_rev", rev: 0 },
  });
  assert.equal((await call(storage, "POST", "approver", { body: { blob: "a", expected_rev: 0 } })).body.rev, 1);
  assert.equal((await call(storage, "POST", "approver", { body: { blob: "b", expected_rev: 1 } })).body.rev, 2);
  const stale = await call(storage, "POST", "approver", { body: { blob: "stale", expected_rev: 1 } });
  assert.equal(stale.status, 409);
  assert.equal(stale.body.rev, 2);
  assert.equal((await call(storage, "GET", "approver")).body.blob, "b");
  for (const bad of [-1, 1.5, "1"]) {
    assert.equal((await call(storage, "POST", "approver", { body: { blob: "x", expected_rev: bad } })).status, 400);
  }
});

test("concurrent writers with the same expected_rev: exactly one wins", async () => {
  const storage = new SerializedStorage();
  await call(storage, "POST", "approver", { body: { blob: "base" } });
  const results = await Promise.all(
    Array.from({ length: 8 }, () => call(storage, "POST", "approver", { body: { blob: "w", expected_rev: 1 } })),
  );
  const statuses = results.map((r) => r.status).sort();
  assert.deepEqual(statuses, [200, 409, 409, 409, 409, 409, 409, 409]);
  assert.equal((await call(storage, "GET", "approver")).body.rev, 2);
});

test("since_rev returns 304 when unchanged and full body otherwise", async () => {
  const storage = new SerializedStorage();
  assert.equal((await call(storage, "GET", "approver", { query: "?since_rev=0" })).status, 404);
  await call(storage, "POST", "approver", { body: { blob: "one" } });
  assert.deepEqual(await call(storage, "GET", "approver", { query: "?since_rev=1" }), { status: 304, body: null });
  const changed = await call(storage, "GET", "approver", { query: "?since_rev=0" });
  assert.equal(changed.status, 200);
  assert.equal(changed.body.rev, 1);
  for (const bad of ["-1", "abc", "1.5", "+1", "1234567890123456"]) {
    assert.equal((await call(storage, "GET", "approver", { query: `?since_rev=${bad}` })).status, 400);
  }
});

test("legacy record without rev reads as rev 1; tenants are isolated; requester rejected", async () => {
  const storage = new SerializedStorage();
  storage.map.set("vault:t1", { blob: "old", wrap: "w", updatedAt: 1 });
  const legacy = await call(storage, "GET", "approver");
  assert.equal(legacy.body.rev, 1);
  assert.equal((await call(storage, "POST", "approver", { body: { blob: "new", expected_rev: 1 } })).body.rev, 2);
  assert.equal((await call(storage, "POST", "approverB", { body: { blob: "b", expected_rev: 0 } })).body.rev, 1);
  assert.equal((await call(storage, "GET", "approver")).body.blob, "new");
  assert.equal((await call(storage, "POST", "requester", { body: { blob: "x" } })).status, 401);
});

test("POST 200 returns updated_at equal to what GET then reports", async () => {
  const storage = new SerializedStorage();
  const put = await call(storage, "POST", "approver", { body: { blob: "one", wrap: "w", expected_rev: 0 } });
  assert.equal(put.status, 200);
  assert.ok(!Number.isNaN(Date.parse(put.body.updated_at)));
  const got = await call(storage, "GET", "approver");
  assert.equal(got.body.updated_at, put.body.updated_at);
});

test("non-string wrap is rejected with 400 and never clears the stored wrap", async () => {
  const storage = new SerializedStorage();
  await call(storage, "POST", "approver", { body: { blob: "one", wrap: "keep-wrap" } });
  for (const bad of [123, null, { x: 1 }, ["w"], true]) {
    const res = await call(storage, "POST", "approver", { body: { blob: "two", wrap: bad } });
    assert.equal(res.status, 400, `wrap=${JSON.stringify(bad)}`);
  }
  const got = await call(storage, "GET", "approver");
  assert.equal(got.body.wrap, "keep-wrap");
  assert.equal(got.body.blob, "one");
  assert.equal(got.body.rev, 1);
});

test("expected_rev above Number.MAX_SAFE_INTEGER is rejected", async () => {
  const storage = new SerializedStorage();
  const res = await call(storage, "POST", "approver", { body: { blob: "x", expected_rev: 9007199254740992 } });
  assert.equal(res.status, 400);
});

function intakeReq(method, token, body) {
  return new Request("https://broker.test/v1/vault/intake-key", {
    method,
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}

async function callIntake(storage, method, token, body) {
  const response = await handleVaultIntakeKey(intakeReq(method, token, body), deps(storage));
  const text = await response.text();
  return { status: response.status, body: text === "" ? null : JSON.parse(text) };
}

test("intake key get/put validates shape, persists per tenant, and requires approver", async () => {
  const storage = new SerializedStorage();
  const pub = "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4";
  assert.equal((await callIntake(storage, "GET", "approver")).status, 404);
  const put = await callIntake(storage, "PUT", "approver", { intake_pub: pub });
  assert.equal(put.status, 200);
  assert.equal(put.body.intake_pub, pub);
  assert.ok(!Number.isNaN(Date.parse(put.body.updated_at)));
  const got = await callIntake(storage, "GET", "approver");
  assert.equal(got.status, 200);
  assert.deepEqual(got.body, put.body);
  assert.equal((await callIntake(storage, "GET", "approverB")).status, 404);
  assert.equal((await callIntake(storage, "GET", "requester")).status, 200);
  assert.equal((await callIntake(storage, "PUT", "requester", { intake_pub: pub })).status, 401);
  for (const bad of ["", "AAAA", `${pub}=`, ` ${pub}`, `${pub}x`, `${pub.slice(0, -1)}5`, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"]) {
    assert.equal((await callIntake(storage, "PUT", "approver", { intake_pub: bad })).status, 400, `bad=${bad}`);
  }
  assert.equal((await callIntake(storage, "PUT", "approver", { intake_pub: pub, extra: true })).status, 400);
});

test("intake key overwrite requires explicit replace and same-key rewrite stays idempotent", async () => {
  const storage = new SerializedStorage();
  const pub = "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4";
  const alt = "7v4zGcDUp9WkQ9cWJY1K5PV7KjjRZh8rWjWQ7A5K2S0";
  assert.equal((await callIntake(storage, "PUT", "approver", { intake_pub: pub })).status, 200);
  assert.equal((await callIntake(storage, "PUT", "approver", { intake_pub: alt })).status, 409);
  assert.equal((await callIntake(storage, "GET", "approver")).body.intake_pub, pub);
  assert.equal((await callIntake(storage, "PUT", "approver", { intake_pub: pub })).status, 200);
  const replaced = await callIntake(storage, "PUT", "approver", { intake_pub: alt, replace: true });
  assert.equal(replaced.status, 200);
  assert.equal((await callIntake(storage, "GET", "approver")).body.intake_pub, alt);
  assert.equal((await callIntake(storage, "PUT", "approver", { intake_pub: alt, replace: "true" })).status, 400);
});
