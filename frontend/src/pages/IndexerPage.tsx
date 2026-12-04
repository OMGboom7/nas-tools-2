import { useEffect, useRef, useState } from "react";
import { addSearchResource, ApiError } from "../api/client";
import { browseSite, configuredIndexers, indexerStatistics, selectedIndexers, type IndexerOption, type IndexerStat, type SiteResource } from "../api/indexers";

import "./IndexerPage.css";

type View = { kind: "sites" | "selected"; rows: IndexerOption[] } | { kind: "stats"; rows: IndexerStat[] } | { kind: "resources"; rows: SiteResource[] };

export function IndexerPage({ token, path, navigate, onExpired }: {token: string; path: string; navigate: (url: string) => void; onExpired: () => void}) {
  const [pathname, query] = path.split("?", 2);
  const params = new URLSearchParams(query);
  const site = params.get("site") || "", title = params.get("title") || site;
  const page = Number(params.get("page") || "0"), keyword = params.get("keyword") || "";
  const [input, setInput] = useState(keyword);
  const [view, setView] = useState<View>();
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  const [receipts, setReceipts] = useState<Record<string, string>>({});
  const submitted = useRef(new Set<string>());
  useEffect(() => {
    let active = true;
    setError(""); setView(undefined);
    async function load(): Promise<View> {
      if (pathname === "/indexer-statistics") return { kind: "stats", rows: await indexerStatistics(token) };
      if (pathname === "/selected-indexers") return { kind: "selected", rows: await selectedIndexers(token) };
      if (pathname === "/resources") {
        if (!site || !Number.isInteger(page) || page < 0 || page > 10000) throw new Error("站点或页码无效");
        return { kind: "resources", rows: await browseSite(token, site, page, keyword) };
      }
      return { kind: "sites", rows: await configuredIndexers(token) };
    }
    load().then(data => { if (active) setView(data); }).catch(e => {
      if (!active) return;
      if (e instanceof ApiError && e.code === 401) onExpired();
      else setError(e instanceof Error ? e.message : "读取失败");
    });
    return () => { active = false; };
  }, [token, path, retry, onExpired, pathname, site, page, keyword]);

  function open(id: string, name: string, next = 0, term = "") {
    const q = new URLSearchParams({ site: id, title: name, page: String(next) });
    if (term) q.set("keyword", term);
    navigate("/resources?" + q);
  }
  async function download(id: string) {
    if (submitted.current.has(id)) return;
    submitted.current.add(id);
    setReceipts(r => ({ ...r, [id]: "提交中…" }));
    try {
      const message = await addSearchResource(token, id);
      setReceipts(r => ({ ...r, [id]: message }));
    } catch (e) {
      submitted.current.delete(id);
      if (e instanceof ApiError && e.code === 401) onExpired();
      else setReceipts(r => ({ ...r, [id]: e instanceof Error ? e.message : "下载提交失败" }));
    }
  }
  function renderContent() {
    if (error) return <p role="alert">{error} <button onClick={() => setRetry(n => n + 1)}>重试</button></p>;
    if (!view) return <p role="status">读取中…</p>;
    switch (view.kind) {
      case "stats":
        if (!view.rows.length) return <p>暂无索引请求记录。</p>;
        return <div className="indexer-table"><table>
          <thead><tr><th>索引器</th><th>总请求</th><th>成功</th><th>失败</th><th>平均耗时（秒）</th></tr></thead>
          <tbody>{view.rows.map(row => <tr key={JSON.stringify(row.name)}>
            <td>{row.name || "未命名"}</td><td>{row.total}</td><td>{row.success}</td>
            <td>{row.fail}</td><td>{row.avg.toFixed(1)}</td>
          </tr>)}</tbody>
        </table></div>;
      case "resources":
        return <>
          {view.rows.length ? <div className="indexer-table"><table>
            <thead><tr><th>资源</th><th>大小</th><th>做种</th><th>下载中</th><th>操作</th></tr></thead>
            <tbody>{view.rows.map(row => <tr key={row.resourceId}>
              <td>{row.title}{row.freeleech && " · 免费下载流量"}<small>{row.description}</small></td>
              <td>{(row.size / 1048576).toLocaleString(undefined, { maximumFractionDigits: 1 })} MiB</td>
              <td>{row.seeders ?? "—"}</td><td>{row.peers ?? "—"}</td>
              <td>
                <button disabled={submitted.current.has(row.resourceId)} onClick={() => void download(row.resourceId)}>添加下载</button>
                <span role="status">{receipts[row.resourceId]}</span>
              </td>
            </tr>)}</tbody>
          </table></div> : <p>本页没有匹配的资源。</p>}
          <nav aria-label="资源分页">
            <button disabled={page === 0} onClick={() => open(site, title, page - 1, keyword)}>上一页</button>
            第 {page + 1} 页
            <button disabled={!view.rows.length || page >= 10000} onClick={() => open(site, title, page + 1, keyword)}>下一页</button>
          </nav>
        </>;
      default:
        if (!view.rows.length) return <p>{view.kind === "sites" ? "暂无可浏览的已配置站点。" : "尚未选用索引器。"}</p>;
        return <ul>{view.rows.map(item => <li key={item.id}>
          {view.kind === "sites" || /-(jackett|prowlarr)$/.test(item.id)
            ? <button onClick={() => open(item.id, item.name)}>{item.name}</button> : item.name} · {item.domain}
        </li>)}</ul>;
    }
  }

  const heading = pathname === "/resources" ? title : pathname === "/indexer-statistics" ? "索引器统计" :
    pathname === "/selected-indexers" ? "已选索引器" : "站点资源";
  return <section className="service-card indexer-page">
    <h1>{heading}</h1>
    <nav aria-label="索引器">
      <button onClick={() => navigate("/sitelist")}>可浏览站点</button>
      <button onClick={() => navigate("/selected-indexers")}>已选索引器</button>
      <button onClick={() => navigate("/indexer-statistics")}>索引器统计</button>
    </nav>
    {pathname === "/resources" && <form onSubmit={event => {
      event.preventDefault();
      if (input === keyword && page === 0) setRetry(n => n + 1);
      else open(site, title, 0, input);
    }}>
      <label>资源关键词 <input value={input} onChange={event => setInput(event.target.value)} maxLength={1024} /></label>
      <button>搜索</button>
    </form>}
    {renderContent()}
  </section>;
}
