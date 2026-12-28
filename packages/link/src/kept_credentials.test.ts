import { expect, test } from "bun:test";

import type { LinkPlatform } from "./contracts.js";
import { decodeCredentials, encodeCredentials, type LinkCredentialMap } from "./credentials.js";
import { linkHash } from "./grants.js";
import {
  openChildTokenCredentials,
  refreshKeptCredentials,
  sealChildTokenCredentials,
} from "./kept_credentials.js";
import { fakeFetch, jsonResponse } from "./test_support.js";

const NOW = new Date("2026-12-10T12:00:00Z");
const SESSION_SECRET = "test-session-secret-0123456789abcdef";

function makeRefreshLink(options: {
  plans: Array<{ id: string; provider: "anthropic_claude_code" | "openai_codex" }>;
  hashes: Map<string, string | null>;
  oauthFetch: typeof fetch;
}): LinkPlatform {
  return {
    oauthFetch: options.oauthFetch,
    grantForRefreshToken: async () => ({
      id: "grant_1",
      clientId: "app_1",
      subject: "lu_1",
      createdAt: NOW,
      lastUsedAt: null,
      revokedAt: null,
      credentialIds: options.plans.map((p) => p.id),
      subscriptions: options.plans.map((p) => ({
        id: p.id,
        provider: p.provider,
        name: p.id,
        label: null,
        accountEmail: null,
        keptBy: "app" as const,
        appClientId: "app_1",
        status: "available" as const,
        unavailableUntil: null,
        unavailableReason: null,
        usage: null,
        lastUsedAt: null,
      })),
    }),
    deliveredRefreshHash: async (id: string) => options.hashes.get(id) ?? null,
    compareAndSwapRefreshHash: async (id: string, expectedHash: string | null, nextHash: string) => {
      const current = options.hashes.get(id) ?? null;
      if (current !== expectedHash) return false;
      options.hashes.set(id, nextHash);
      return true;
    },
  } as unknown as LinkPlatform;
}

test("refreshKeptCredentials records its rotation after a stale takeover of the same token was released", async () => {
  const hashes = new Map<string, string | null>([["p1", linkHash("rt_1")]]);
  // While the provider rotates rt_1, a caller presenting rt_1 takes our claim
  // over as stale, fails at the provider, and releases it back to rt_1's hash.
  const oauthFetch = fakeFetch([jsonResponse({ access_token: "fresh", refresh_token: "rt_2", expires_in: 3600 })]);
  const link = makeRefreshLink({ plans: [{ id: "p1", provider: "anthropic_claude_code" }], hashes, oauthFetch: oauthFetch as unknown as typeof fetch });
  const swap = link.compareAndSwapRefreshHash;
  let tookOver = false;
  link.compareAndSwapRefreshHash = async (id, expectedHash, nextHash) => {
    if (!tookOver && nextHash === linkHash("rt_2")) {
      tookOver = true;
      hashes.set(id, linkHash("rt_1"));
    }
    return await swap(id, expectedHash, nextHash);
  };
  const expiring = encodeCredentials({
    p1: { kind: "anthropic_claude_code", access_token: "old", refresh_token: "rt_1", expires_at: new Date(NOW.getTime() + 60_000).toISOString() },
  });
  const result = await refreshKeptCredentials(link, { clientId: "app_1", refreshToken: "dlk_rt_1", credentials: expiring }, { now: NOW });
  expect(decodeCredentials(result.credentials).p1).toMatchObject({ refresh_token: "rt_2" });
  expect(hashes.get("p1")).toBe(linkHash("rt_2"));
});

test("refreshKeptCredentials keeps entries unchanged on 408/429 and releases the claim for retry", async () => {
  const hashes = new Map<string, string | null>([["p1", linkHash("rt_1")]]);
  const oauthFetch = fakeFetch([
    jsonResponse({ error: "timeout" }, 408),
    jsonResponse({ error: "rate_limited" }, 429),
    jsonResponse({ access_token: "fresh-after-retry", refresh_token: "rt_2", expires_in: 3600 }),
  ]);
  const link = makeRefreshLink({
    plans: [{ id: "p1", provider: "anthropic_claude_code" }],
    hashes,
    oauthFetch: oauthFetch as unknown as typeof fetch,
  });
  const expiring = encodeCredentials({
    p1: {
      kind: "anthropic_claude_code",
      access_token: "old",
      refresh_token: "rt_1",
      expires_at: new Date(NOW.getTime() + 60_000).toISOString(),
    },
  });

  // 408: kept unchanged, not dropped, hash restored.
  const r408 = await refreshKeptCredentials(link, { clientId: "app_1", refreshToken: "dlk_rt_1", credentials: expiring }, { now: NOW });
  expect(r408.dropped).toEqual([]);
  expect(decodeCredentials(r408.credentials).p1).toMatchObject({ access_token: "old", refresh_token: "rt_1" });
  expect(hashes.get("p1")).toBe(linkHash("rt_1"));

  // 429: kept unchanged, not dropped, hash restored.
  const r429 = await refreshKeptCredentials(link, { clientId: "app_1", refreshToken: "dlk_rt_1", credentials: expiring }, { now: NOW });
  expect(r429.dropped).toEqual([]);
  expect(decodeCredentials(r429.credentials).p1).toMatchObject({ access_token: "old", refresh_token: "rt_1" });
  expect(hashes.get("p1")).toBe(linkHash("rt_1"));

  // Subsequent retry succeeds cleanly.
  const rOk = await refreshKeptCredentials(link, { clientId: "app_1", refreshToken: "dlk_rt_1", credentials: expiring }, { now: NOW });
  expect(rOk.dropped).toEqual([]);
  expect(decodeCredentials(rOk.credentials).p1).toMatchObject({ access_token: "fresh-after-retry", refresh_token: "rt_2" });
  expect(hashes.get("p1")).toBe(linkHash("rt_2"));
});

test("refreshKeptCredentials gates provider calls via pre-call CAS so concurrent callers get 409 without double-rotating", async () => {
  const hashes = new Map<string, string | null>([["p1", linkHash("rt_1")]]);
  let releaseProvider!: () => void;
  let providerCalls = 0;
  let gatedFetch!: ReturnType<typeof fakeFetch>;
  const providerStarted = new Promise<void>((resolve) => {
    const gate = new Promise<void>((done) => { releaseProvider = done; });
    const inner = fakeFetch([
      jsonResponse({ access_token: "winner-access", refresh_token: "rt_winner", expires_in: 3600 }),
    ]);
    gatedFetch = Object.assign(
      async (url: string, init: RequestInit) => {
        providerCalls += 1;
        resolve();
        await gate;
        return inner(url, init);
      },
      { calls: inner.calls },
    );
  });
  const link = makeRefreshLink({
    plans: [{ id: "p1", provider: "anthropic_claude_code" }],
    hashes,
    oauthFetch: gatedFetch as unknown as typeof fetch,
  });
  const expiring = encodeCredentials({
    p1: {
      kind: "anthropic_claude_code",
      access_token: "old",
      refresh_token: "rt_1",
      expires_at: new Date(NOW.getTime() + 60_000).toISOString(),
    },
  });

  const first = refreshKeptCredentials(link, { clientId: "app_1", refreshToken: "dlk_rt_1", credentials: expiring }, { now: NOW });
  await providerStarted;

  // Concurrent second caller sees the live pending claim and fails 409 without calling the provider.
  await expect(
    refreshKeptCredentials(link, { clientId: "app_1", refreshToken: "dlk_rt_1", credentials: expiring }, { now: NOW }),
  ).rejects.toMatchObject({ status: 409, code: "refresh_race" });
  expect(providerCalls).toBe(1);

  releaseProvider();
  const won = await first;
  expect(gatedFetch.calls).toHaveLength(1);
  expect(decodeCredentials(won.credentials).p1).toMatchObject({
    access_token: "winner-access",
    refresh_token: "rt_winner",
  });
  expect(hashes.get("p1")).toBe(linkHash("rt_winner"));

  // A stale pending claim (>60s old, matching refresh token) can be reclaimed after a crash.
  hashes.set("p1", `pending:${NOW.getTime() - 61_000}:${linkHash("rt_winner")}:dead-process`);
  const reclaimFetch = fakeFetch([
    jsonResponse({ access_token: "reclaimed-access", refresh_token: "rt_reclaimed", expires_in: 3600 }),
  ]);
  const reclaimLink = makeRefreshLink({
    plans: [{ id: "p1", provider: "anthropic_claude_code" }],
    hashes,
    oauthFetch: reclaimFetch as unknown as typeof fetch,
  });
  const expiringWinner = encodeCredentials({
    p1: {
      kind: "anthropic_claude_code",
      access_token: "winner-access",
      refresh_token: "rt_winner",
      expires_at: new Date(NOW.getTime() + 60_000).toISOString(),
    },
  });
  const reclaimed = await refreshKeptCredentials(
    reclaimLink,
    { clientId: "app_1", refreshToken: "dlk_rt_1", credentials: expiringWinner },
    { now: NOW },
  );
  expect(decodeCredentials(reclaimed.credentials).p1).toMatchObject({
    access_token: "reclaimed-access",
    refresh_token: "rt_reclaimed",
  });
  expect(hashes.get("p1")).toBe(linkHash("rt_reclaimed"));
});

test("refreshKeptCredentials never discards an already-rotated plan when a second plan hits a 5xx outage", async () => {
  const hashes = new Map<string, string | null>([
    ["p1", linkHash("rt_p1")],
    ["p2", linkHash("rt_p2")],
  ]);
  const oauthFetch = fakeFetch([
    jsonResponse({ access_token: "p1-new", refresh_token: "rt_p1_new", expires_in: 3600 }),
    jsonResponse({ error: "unavailable" }, 503),
  ]);
  const link = makeRefreshLink({
    plans: [
      { id: "p1", provider: "anthropic_claude_code" },
      { id: "p2", provider: "anthropic_claude_code" },
    ],
    hashes,
    oauthFetch: oauthFetch as unknown as typeof fetch,
  });
  const bundle = encodeCredentials({
    p1: {
      kind: "anthropic_claude_code",
      access_token: "p1-old",
      refresh_token: "rt_p1",
      expires_at: new Date(NOW.getTime() + 60_000).toISOString(),
    },
    p2: {
      kind: "anthropic_claude_code",
      access_token: "p2-old",
      refresh_token: "rt_p2",
      expires_at: new Date(NOW.getTime() + 60_000).toISOString(),
    },
  });

  const result = await refreshKeptCredentials(
    link,
    { clientId: "app_1", refreshToken: "dlk_rt_1", credentials: bundle },
    { now: NOW },
  );
  expect(result.dropped).toEqual([]);
  const decoded = decodeCredentials(result.credentials);
  expect(decoded.p1).toMatchObject({ access_token: "p1-new", refresh_token: "rt_p1_new" });
  expect(decoded.p2).toMatchObject({ access_token: "p2-old", refresh_token: "rt_p2" });
  expect(hashes.get("p1")).toBe(linkHash("rt_p1_new"));
  expect(hashes.get("p2")).toBe(linkHash("rt_p2"));
});

test("child-token sealing round-trips access tokens only and rejects tampering or wrong key", () => {
  const bundle: LinkCredentialMap = {
    lkp_1: {
      kind: "openai_codex",
      access_token: "provider-access-secret",
      refresh_token: "provider-refresh-secret-must-not-be-carried",
      expires_at: "2026-12-10T15:00:00.000Z",
      account_id: "acct_1",
    },
    key_1: { kind: "api_key", provider: "openai", key: "sk-app-key-secret" },
  };
  const suffix = sealChildTokenCredentials(SESSION_SECRET, bundle);
  expect(suffix).not.toContain(".");
  const token = `dlk_ct_randomPrefix123.${suffix}`;
  const opened = openChildTokenCredentials(SESSION_SECRET, token);
  expect(opened).toEqual({
    lkp_1: {
      kind: "openai_codex",
      access_token: "provider-access-secret",
      expires_at: "2026-12-10T15:00:00.000Z",
      account_id: "acct_1",
    },
    key_1: { kind: "api_key", provider: "openai", key: "sk-app-key-secret" },
  });
  expect("refresh_token" in opened!.lkp_1!).toBe(false);
  expect(openChildTokenCredentials(SESSION_SECRET, "dlk_ct_plainNoSuffix")).toBeNull();
  expect(() => openChildTokenCredentials("different-secret", token)).toThrow();
  expect(() => openChildTokenCredentials(SESSION_SECRET, `${token.slice(0, -2)}AA`)).toThrow();
});
