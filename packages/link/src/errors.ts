/* The errors only Dari Link's own endpoints and rules raise. Those the gateway
   raises too, with their codes, are its own (grants/errors.ts). */

import { HttpError, providerLabel, SUBSCRIPTION_PLAN_LABELS, subscriptionModelProvider, type LinkUnavailable, type SubscriptionKind } from "@mupt-ai/dari-gateway/platform";
import type { LinkSpend, LinkSubscription } from "./contracts.js";

/** Who ended a grant. */
export const LINK_REVOKERS = ["user", "app", "reuse_detected"] as const;

export type LinkRevoker = (typeof LINK_REVOKERS)[number];

export function linkTokenExpired(): HttpError {
  return new HttpError(401, "This Dari Link token expired. Refresh it and retry.", "link_token_expired");
}

export function linkGrantRevoked(revokedBy: string | null, revokedAt: string | null): HttpError {
  const who = revokedBy === "user"
    ? "The user revoked this Dari Link grant."
    : revokedBy === "app"
      ? "The app revoked this Dari Link grant."
      : revokedBy === "reuse_detected"
        ? "This Dari Link grant was revoked because a rotated refresh token was used again."
        : "This Dari Link grant was revoked.";
  return new HttpError(401, `${who} The user must link again.`, "grant_revoked", undefined, undefined, {
    ...(revokedBy === null ? {} : { revoked_by: revokedBy }),
    ...(revokedAt === null ? {} : { revoked_at: revokedAt }),
  });
}

/** The grant used the most tokens the user allowed it in a window. */
export function budgetExhausted(resetsAt: Date): LinkUnavailable {
  return {
    code: "grant_budget_exhausted",
    message: `This Dari Link grant used the most tokens the user allowed this app. It is back at ${resetsAt.toISOString()}.`,
    resets_at: resetsAt.toISOString(),
  };
}

/** Every plan and key of the grant is at the monthly spend limit its user set. */
export function limitsReached(resetsAt: Date): LinkUnavailable {
  return {
    code: "grant_budget_exhausted",
    message: `Every plan and API key of this Dari Link grant is at the limit the user set. The first is back at ${resetsAt.toISOString()}.`,
    resets_at: resetsAt.toISOString(),
  };
}

/**
 * Why each model provider whose granted plans or keys are at the limits the
 * user set for the app is not served: keyed by the provider whose models the
 * plan or key serves, as `link_unavailable` is.
 */
export function userLimitsReached(
  reached: readonly { plan: LinkSubscription; spend: LinkSpend }[],
): Record<string, LinkUnavailable> {
  const byProvider = new Map<string, { plan: LinkSubscription; spend: LinkSpend }[]>();
  for (const entry of reached) {
    const provider = entry.plan.apiKeyProvider ?? subscriptionModelProvider(entry.plan.provider as SubscriptionKind);
    byProvider.set(provider, [...(byProvider.get(provider) ?? []), entry]);
  }
  return Object.fromEntries([...byProvider].map(([provider, entries]) => {
    const resetsAt = new Date(Math.min(...entries.map(({ spend }) => Date.parse(spend.resetsAt!))));
    const which = entries.map(({ plan, spend }) => {
      const what = plan.apiKeyProvider === undefined
        ? `${SUBSCRIPTION_PLAN_LABELS[plan.provider as SubscriptionKind] ?? plan.name} plan`
        : `${providerLabel(plan.apiKeyProvider)} API key`;
      const limit = spend.monthlyUsd !== null ? `${usd(spend.monthlyUsd)} monthly` : `${spend.maxPercent}% usage`;
      return `${what} is at the ${limit} limit`;
    });
    return [provider, {
      code: "grant_budget_exhausted",
      message: `This Dari Link grant's ${which.join(" and its ")} the user set for this app. It is back at ${resetsAt.toISOString()}.`,
      resets_at: resetsAt.toISOString(),
    }];
  }));
}

function usd(amount: number): string {
  return `$${Number.isInteger(amount) ? amount : amount.toFixed(2)}`;
}
