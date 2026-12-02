import { useEffect, useState } from "react";
import { ApiError, getRecommendationList, type RecommendationItem } from "../api/client";
import { mediaDetailPath } from "../utils/mediaDetail";
import filterGroups from "./recommendationFilters.json";

const lists: Record<string, string> = {
  "TRENDING:": "本周趋势", "MOV:hm": "TMDB 热门电影", "TV:ht": "TMDB 热门剧集",
  "MOV:nm": "TMDB 正在上映", "TV:nt": "TMDB 正在播出", "MOV:dbom": "豆瓣正在上映",
  "MOV:dbhm": "豆瓣热门电影", "TV:dbht": "豆瓣热门剧集", "TV:dbdh": "豆瓣热门动画",
  "MOV:dbnm": "豆瓣即将上映", "MOV:dbtop": "豆瓣 Top 250", "TV:dbzy": "豆瓣热门综艺",
  "TV:dbct": "华语口碑剧集", "TV:dbgt": "全球口碑剧集", "TV:bangumi": "Bangumi 每日放送",
  "DISCOVER:MOV": "TMDB 电影筛选", "DISCOVER:TV": "TMDB 剧集筛选",
  "DOUBANTAG:MOV": "豆瓣电影筛选", "DOUBANTAG:TV": "豆瓣剧集筛选", "DOWNLOADED:": "近期下载",
};
const oldPaths: Record<string, string> = {
  "/ranking": "TRENDING:", "/bangumi": "TV:bangumi", "/tmdb_movie": "DISCOVER:MOV", "/tmdb_tv": "DISCOVER:TV",
  "/douban_movie": "DOUBANTAG:MOV", "/douban_tv": "DOUBANTAG:TV", "/downloaded": "DOWNLOADED:",
};

export function recommendationRoute(path: string, search: string): string | null {
  const defaults = oldPaths[path] || (path === "/recommend" && !search ? "TRENDING:" : "");
  if (!defaults) return null;
  const [type, subtype] = defaults.split(":");
  const query = new URLSearchParams(search);
  query.set("type", type);
  query.set("subtype", subtype);
  return "/recommend?" + query;
}

type Props = { token: string; query: URLSearchParams; onNavigate: (path: string) => void; onSessionExpired: () => void };
type Filter = { name: string; options: { name: string; value: string }[] };
export function RecommendationPage({ token, query, onNavigate, onSessionExpired }: Props) {
  const type = query.get("type") || "TRENDING", subtype = query.get("subtype") || "";
  const key = type + ":" + subtype;
  const page = Math.max(1, Number.parseInt(query.get("page") || "", 10) || 1);
  const body = new URLSearchParams(query);
  body.set("type", type);
  body.set("subtype", subtype);
  body.set("page", String(page));
  const request = body.toString();
  const [items, setItems] = useState<RecommendationItem[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    getRecommendationList(token, new URLSearchParams(request), controller.signal).then(data => {
      if (!controller.signal.aborted) setItems(data);
    }).catch(err => {
      if (controller.signal.aborted) return;
      if (err instanceof ApiError && err.code === 401) onSessionExpired();
      else setError(err instanceof Error ? err.message : "推荐列表暂不可用");
    });
    return () => controller.abort();
  }, [token, request]);
  const group = (type === "DISCOVER" ? "tmdb_" : type === "DOUBANTAG" ? "douban_" : "") + (subtype === "MOV" ? "movie" : "tv");
  const filters: Record<string, Filter> = filterGroups[group as keyof typeof filterGroups] || {};
  let params: Record<string, string> = {};
  try { params = JSON.parse(query.get("params") || "{}") || {}; } catch { /* Server reports invalid bookmarked filters. */ }
  function navigate(changes: Record<string, string>, reset = false) {
    const next = reset ? new URLSearchParams() : new URLSearchParams(query);
    for (const [name, value] of Object.entries(changes)) next.set(name, value);
    onNavigate("/recommend?" + next);
  }
  const title = query.get("title") || lists[key] || ({ sim: "相似作品", more: "更多推荐" }[subtype]) || "推荐列表";
  return <section className="content-section">
    <h1>{title}</h1>
    <label>榜单 <select value={key} onChange={e => {
      const [nextType, nextSubtype] = e.target.value.split(":");
      navigate({ type: nextType, subtype: nextSubtype, page: "1" }, true);
    }}>
      {!lists[key] && <option value={key}>{title}</option>}
      {Object.entries(lists).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
    </select></label>
    {Object.entries(filters).map(([id, field]) => <label key={id}>{field.name} <select value={params[id] ?? field.options[0].value}
      onChange={e => navigate({ params: JSON.stringify({ ...params, [id]: e.target.value }), page: "1" })}>
      {field.options.map(o => <option key={o.value} value={o.value}>{o.name}</option>)}
    </select></label>)}
    {subtype === "bangumi" && <label>星期 <select value={query.get("week") || ""} onChange={e => navigate({ week: e.target.value, page: "1" })}>
      {["全部", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六", "星期日"].map((d,i) => <option key={d} value={i || ""}>{d}</option>)}
    </select></label>}
    {error && <p role="alert">{error}</p>}
    {!error && !items && <p role="status">正在读取推荐列表…</p>}
    {items && <>
      <div className="discovery-grid">{items.map((item, i) => {
        const path = mediaDetailPath(item.type, String(item.id)), name = item.title || "标题未知";
        return <article className="discovery-card" key={i}>
          {item.image && <div className="discovery-poster"><img src={item.image} alt="" loading="lazy" referrerPolicy="no-referrer" /></div>}
          <div className="discovery-card__body"><h2>{path ? <a href={path}>{name}</a> : name}</h2>
            <p>{[item.media_type, item.year, item.weekday].filter(Boolean).join(" · ")}</p>
            {item.fav === "1" && <p>已订阅</p>}{item.fav === "2" && <p>已入库</p>}
          </div>
        </article>;
      })}</div>
      {!items.length && <p>这一页没有推荐条目。</p>}
      <nav className="discovery-pager" aria-label="推荐列表分页">
        <button disabled={page <= 1} onClick={() => navigate({ page: String(page - 1) })}>上一页</button>
        <span>第 {page} 页</span>
        <button disabled={!items.length} onClick={() => navigate({ page: String(page + 1) })}>下一页</button>
      </nav>
    </>}
  </section>;
}
