import { useEffect, useState } from "react";
import {
  ApiError, changeRecognitionCache, clearRecognitionCache, listRecognitionCache,
  type RecognitionCachePage, type RecognitionCacheRow,
} from "../api/client";

type Action = { kind: "rename" | "delete"; row: RecognitionCacheRow } | { kind: "clear" };

function positiveInteger(value: string | null, fallback: number, max = Number.MAX_SAFE_INTEGER) {
  const n = Number(value);
  return Number.isSafeInteger(n) && n > 0 && n <= max ? n : fallback;
}

async function readPage(token: string, term: string, requested: number, size: number) {
  let result = await listRecognitionCache(token, term, requested, size);
  const page = Math.min(requested, Math.max(1, Math.ceil(result.total / size)));
  if (page < requested) result = await listRecognitionCache(token, term, page, size);
  return { result, page };
}

type Props = { token: string; onSessionExpired: () => void; bookmark?: string };

export function RecognitionCachePanel({ token, onSessionExpired, bookmark }: Props) {
  const params = new URLSearchParams(bookmark);
  const initialTerm = params.get("s") ?? "";
  const initialPage = positiveInteger(params.get("page"), 1);
  const size = positiveInteger(params.get("pagenum"), bookmark === undefined ? 25 : 30, 10000);
  const [data, setData] = useState<RecognitionCachePage>();
  const [input, setInput] = useState(initialTerm);
  const [search, setSearch] = useState(initialTerm);
  const [page, setPage] = useState(initialPage);
  const [busy, setBusy] = useState(bookmark !== undefined);
  const [notice, setNotice] = useState("");
  const [action, setAction] = useState<Action>();
  const [title, setTitle] = useState("");

  useEffect(() => {
    if (bookmark === undefined) return;
    let current = true;
    readPage(token, initialTerm, initialPage, size).then(({ result, page }) => {
      if (current) { setData(result); setPage(page); }
    }).catch((error: unknown) => {
      if (!current) return;
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "识别缓存请求失败");
    }).finally(() => { if (current) setBusy(false); });
    return () => { current = false; };
  }, [token, bookmark, initialTerm, initialPage, size, onSessionExpired]);

  async function load(term: string, next: number) {
    const { result, page } = await readPage(token, term, next, size);
    setData(result);
    setPage(page);
    setSearch(term);
    if (bookmark !== undefined && window.location.pathname === "/tmdbcache") {
      const url = new URL(window.location.href);
      url.searchParams.set("s", term);
      url.searchParams.set("page", String(page));
      window.history.replaceState(window.history.state, "", url);
    }
  }

  async function run(work: () => Promise<void>) {
    setBusy(true);
    setNotice("");
    try { await work(); }
    catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "识别缓存请求失败");
    } finally { setBusy(false); }
  }

  async function save() {
    if (!action) return;
    if (action.kind === "clear") await clearRecognitionCache(token);
    else await changeRecognitionCache(token, action.kind, action.row, title);
    setAction(undefined);
    await load(search, page);
    setNotice("识别缓存已更新");
  }

  return <section className="service-card" aria-label="媒体识别缓存">
    <h2>媒体识别缓存</h2>
    <fieldset disabled={busy}>
      <form onSubmit={(event) => { event.preventDefault(); setAction(undefined); void run(() => load(input, 1)); }}>
        <label>原始名称 <input value={input} onChange={(event) => setInput(event.target.value)} /></label>{" "}
        <button type="submit" className="secondary-button">{data ? "查询" : "查看缓存"}</button>
      </form>
      {data && <>
        <p>共 {data.total} 条识别记录</p>
        {data.items.map((row) => <div className="service-toolbar" key={row.key}>
          <span>{row.key}</span><strong>{row.entry.title}</strong>
          <span>{[row.entry.type, row.entry.year, `TMDB ${row.entry.id}`].filter(Boolean).join(" · ")}</span>
          <button onClick={() => { setAction({ kind: "rename", row }); setTitle(row.entry.title ?? ""); }}>改名</button>
          <button onClick={() => setAction({ kind: "delete", row })}>删除</button>
        </div>)}
        <div className="service-toolbar">
          <button disabled={page <= 1} onClick={() => { setAction(undefined); void run(() => load(search, page - 1)); }}>上一页</button>
          <span>第 {page} 页</span>
          <button disabled={page * size >= data.total} onClick={() => { setAction(undefined); void run(() => load(search, page + 1)); }}>下一页</button>
          <button onClick={() => setAction({ kind: "clear" })}>清空全部缓存</button>
        </div>
      </>}
      {action && <form onSubmit={(event) => { event.preventDefault(); void run(save); }}>
        {action.kind === "clear" ? <p>清空所有识别记录？已保存的人工改名也会删除。</p> :
          <p>{action.kind === "delete" ? "删除这条识别记录？" : "修改识别标题"} {action.row.key}</p>}
        {action.kind === "rename" && <label>新标题 <input required value={title} onChange={(event) => setTitle(event.target.value)} /></label>}
        <button type="submit" disabled={action.kind === "rename" && !title.trim()}>确认</button>
        <button type="button" onClick={() => setAction(undefined)}>取消</button>
      </form>}
    </fieldset>
    {notice && <p role="status">{notice}</p>}
  </section>;
}
