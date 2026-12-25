import type { Api } from "@openholm/admin-sdk";
import { useApi } from "@openholm/admin-sdk";
import { useQuery } from "@tanstack/react-query";

// The redirects API of this module (redirects.go: Redirect, redirectBody, registerAPI), typed by hand: module
// operations are not in the core's generated types.

export interface Redirect {
  id: number;
  // Exact public path with its language prefix.
  from: string;
  // A path on the site or an https:// URL.
  to: string;
  createdBy: number | null;
  // Empty when the account is gone.
  createdByName: string;
  // UTC, 2006-01-02T15:04:05Z.
  createdAt: string;
}

export interface RedirectBody {
  from: string;
  to: string;
}

export const redirectsKey = (site: number) => ["seo", "redirects", site] as const;

export function useRedirects(site: number) {
  const api = useApi();
  return useQuery({ queryKey: redirectsKey(site), queryFn: async () => (await api.request<Redirect[] | null>("GET", `/sites/${site}/redirects`)) ?? [] });
}

export const redirectCalls = (api: Api, site: number) => ({
  create: (body: RedirectBody) => api.request<Redirect>("POST", `/sites/${site}/redirects`, body),
  update: (id: number, body: RedirectBody) => api.request<Redirect>("PUT", `/sites/${site}/redirects/${id}`, body),
  remove: (id: number) => api.request<void>("DELETE", `/sites/${site}/redirects/${id}`),
});
