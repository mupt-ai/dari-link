import type { GatewayPlatform } from "@mupt-ai/dari-gateway/platform";

import type { LinkPlatform } from "./contracts.js";
import { handleLinkRequest, LINK_METADATA_PATH, LINK_ROUTE_PREFIX } from "./endpoints.js";
import { parseRequestCredentials } from "./kept_credentials.js";

/**
 * What a gateway platform adds to serve Dari Link: its endpoints under
 * `/v1/link/`, and the secrets a Link request carries for its own grant.
 */
export function linkGatewayHooks(link: LinkPlatform): Required<Pick<GatewayPlatform, "handleRequest" | "requestCredentials">> {
  return {
    async handleRequest(request, platform) {
      const { pathname } = new URL(request.url);
      if (!pathname.startsWith(LINK_ROUTE_PREFIX) && pathname !== LINK_METADATA_PATH) return null;
      return await handleLinkRequest(request, { link, resolveRouter: (resolve) => platform.resolveRouter(resolve) });
    },
    requestCredentials: (headers, apiKey) =>
      parseRequestCredentials(headers, apiKey, link.approval?.sessionSecret ? () => link.approval.sessionSecret() : undefined),
  };
}
