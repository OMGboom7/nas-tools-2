import { useEffect, useState } from "react";
import { ApiError, searchMediaTitles, type TitleSearchHit } from "../api/client";
import { mediaDetailPath } from "../utils/mediaDetail";

type Props = { token: string; query: URLSearchParams; onNavigate: (path: string) => void; onSessionExpired: () => void };

export function TitleSearchPage({ token, query, onNavigate, onSessionExpired }: Props) {
  const keyword = query.get("keyword") || "";
  const source = ["tmdb", "douban"].includes(query.get("source") || "") ? query.get("source")! : "";
  const page = Math.max(1, Math.min(500, Number.parseInt(query.get("page") || "1", 10) || 1));
  const [hits, setHits] = useState<TitleSearchHit[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!keyword) return;
    const controller = new AbortController();
    searchMediaTitles(token, keyword, source, page, controller.signal).then((items) => {
      if (!controller.signal.aborted) setHits(items);
    }).catch((err) => {
      if (controller.signal.aborted) return;
      if (err instanceof ApiError && err.code === 401) onSessionExpired();
      else setError(err instanceof Error ? err.message : "影视词条查询失败");
    });
    return () => controller.abort();
  }, [keyword, source, page, token]);

  function changePage(number: number) {
    onNavigate("/recommend?" + new URLSearchParams({ type: "SEARCH", keyword, source, page: String(number) }));
  }
  return <section className="content-section">
    <h1>影视搜索</h1>
    <form action="/recommend" method="get">
      <input name="type" type="hidden" value="SEARCH" />
      <label>片名 <input type="search" name="keyword" defaultValue={keyword} required /></label>
      <label>来源 <select name="source" defaultValue={source}>
        <option value="">跟随设置</option><option value="tmdb">TMDB</option><option value="douban">豆瓣</option>
      </select></label>
      <button type="submit">搜索</button>
    </form>
    {error && <p role="alert">{error}</p>}
    {keyword && !error && !hits && <p role="status">正在查询影视词条…</p>}
    {hits && <>
      {!hits.length && <p>这一页没有匹配的影视词条。</p>}
      <div className="discovery-grid">{hits.map((hit, index) => {
        const path = mediaDetailPath(hit.type, String(hit.id));
        return <article className="discovery-card" key={index}>
          {hit.poster && <div className="discovery-poster"><img src={hit.poster} alt="" loading="lazy" /></div>}
          <div className="discovery-card__body"><h2>{path ? <a href={path}>{hit.title}</a> : hit.title}</h2>
            <p>{[hit.type, hit.year].filter(Boolean).join(" · ")}</p>{hit.fav === "1" && <p>已订阅</p>}{hit.fav === "2" && <p>已入库</p>}{hit.overview && <small>{hit.overview}</small>}
          </div>
        </article>;
      })}</div>
      <nav className="discovery-pager" aria-label="搜索结果分页">
        <button type="button" disabled={page <= 1} onClick={() => changePage(page - 1)}>上一页</button><span>第 {page} 页</span>
        <button type="button" disabled={page >= 500 || !hits.length} onClick={() => changePage(page + 1)}>下一页</button>
      </nav>
    </>}
  </section>;
}
