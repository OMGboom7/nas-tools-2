import { ApiError } from "./client";

export type IndexerOption = { id: string; name: string; domain: string; public: boolean };
export type IndexerStat = { name: string | null; total: number; fail: number; success: number; avg: number };
export type SiteResource = { resourceId: string; title: string; description: string; size: number; seeders: number | null; peers: number | null; freeleech: boolean | null };

async function request<T>(token: string, path: string, init: RequestInit = {}): Promise<T> {
  const response = await fetch(path, { ...init, headers: { Authorization: token, ...init.headers } });
  const data = await response.json();
  if (!response.ok || data.code !== 0) throw new ApiError(data.msg || data.message || "无法读取索引器数据", response.ok ? data.code : response.status);
  return data;
}

function command<T>(token: string, cmd: string) {
  return request<T>(token, "/do", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ cmd, data: {} }) });
}

export async function configuredIndexers(token: string) {
  return (await request<{ indexers: IndexerOption[] }>(token, "/api/v1/site/browse/options")).indexers;
}

export async function selectedIndexers(token: string) {
  return (await command<{ indexers: IndexerOption[] }>(token, "get_indexers")).indexers;
}

export async function indexerStatistics(token: string) {
  return (await command<{ data: IndexerStat[] }>(token, "get_indexer_statistics")).data;
}

export async function browseSite(token: string, site: string, page: number, keyword: string) {
  const body = new URLSearchParams({ site, page: String(page) });
  if (keyword) body.set("keyword", keyword);
  return (await request<{ data: { data: SiteResource[] } }>(token, "/api/v1/site/browse", { method: "POST", body })).data.data;
}
