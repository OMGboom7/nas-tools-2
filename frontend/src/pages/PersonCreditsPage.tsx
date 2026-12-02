import { useEffect, useState } from "react";
import { ApiError, getPersonCredits, type PersonCredits } from "../api/client";
import { mediaDetailPath } from "../utils/mediaDetail";

type Props = {
  token: string;
  query: URLSearchParams;
  onNavigate: (path: string) => void;
  onSessionExpired: () => void;
};

export function PersonCreditsPage({ token, query, onNavigate, onSessionExpired }: Props) {
  const id = query.get("personid") || "";
  const filter = query.get("type") || "ALL";
  const page = Number(query.get("page") || 1);
  const [result, setResult] = useState<PersonCredits | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    getPersonCredits(token, id, filter, page, controller.signal).then((data) => {
      if (!controller.signal.aborted) setResult(data);
    }).catch((err) => {
      if (controller.signal.aborted) return;
      if (err instanceof ApiError && err.code === 401) onSessionExpired();
      else setError(err instanceof Error ? err.message : "人物作品暂时无法读取");
    });
    return () => controller.abort();
  }, [token, id, filter, page]);

  function navigate(type: string, nextPage: number) {
    const next = new URLSearchParams(query);
    next.set("type", type);
    next.set("page", String(nextPage));
    onNavigate("/recommend?" + next.toString());
  }

  return <section className="content-section">
    <h1>{query.get("subtitle") || ""}参演作品</h1>
    <nav aria-label="作品类型">
      {Object.entries({ ALL: "全部", MOV: "电影", TV: "电视剧" }).map(([key, label]) =>
        <button key={key} type="button" aria-pressed={filter === key} onClick={() => navigate(key, 1)}>{label}</button>)}
    </nav>
    {error && <p role="alert">{error}</p>}
    {!error && !result && <p role="status">正在读取作品…</p>}
    {result && <>
      <div className="media-detail-related">
        {result.items.map((item, index) => {
          const path = mediaDetailPath(item.type, String(item.id));
          const title = item.title || "标题未知";
          return <article key={index}>
            {item.image && <img src={item.image} alt="" loading="lazy" />}
            <h2>{path ? <a href={path}>{title}</a> : title}</h2>
            <p>{[item.media_type, item.year].filter(Boolean).join(" · ")}</p>
          </article>;
        })}
      </div>
      {!result.items.length && <p>本页没有参演作品。</p>}
      <button type="button" disabled={page <= 1} onClick={() => navigate(filter, page - 1)}>上一页</button>
      <span> 第 {page} 页，共 {result.total} 部作品 </span>
      <button type="button" disabled={page >= Math.ceil(result.total / 20)} onClick={() => navigate(filter, page + 1)}>下一页</button>
    </>}
  </section>;
}
