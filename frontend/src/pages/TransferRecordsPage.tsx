import { useEffect, useState, type FormEvent } from "react";

import { SelectedMediaRemoval } from "./SelectedMediaRemoval";
import type { MediaRemovalSelection } from "../api/mediaRemoval";

type HistoryRow = { ID: number; idText: string; TITLE?: string; TYPE?: string; DATE?: string; SOURCE_PATH?: string; SOURCE_FILENAME?: string; DEST_PATH?: string; DEST_FILENAME?: string; MODE?: string };
type UnknownRow = { idText: string; path: string; to: string; sync_mode: string };
type Records = { total: number; currentPage: number; pageNum: number; result?: HistoryRow[]; items?: UnknownRow[] };
type Props = { admin: boolean; path: string; token: string; onNavigate: (path: string) => void; onSessionExpired: () => void };

async function recordCommand<T>(token: string, cmd: string, data: object, onExpired: () => void): Promise<T> {
  const response = await fetch("/do", { method: "POST", headers: { Authorization: token, "Content-Type": "application/json" }, body: JSON.stringify({ cmd, data }) });
  if (response.status === 401) onExpired();
  const result = await response.json();
  if (!response.ok || (result.code ?? result.retcode) !== 0) throw new Error(result.message || result.msg || "整理记录操作失败");
  return result as T;
}

export function TransferRecordsPage({ path, token, admin, onNavigate, onSessionExpired }: Props) {
  const [route, query] = path.split("?");
  const unknown = route === "/unidentification";
  const params = new URLSearchParams(query);
  const keyword = params.get("s") || "";
  const page = Number(params.get("page") || 1);
  const size = Number(params.get("pagenum") || 30);
  const [search, setSearch] = useState(keyword);
  const [records, setRecords] = useState<Records>();
  const [revision, setRevision] = useState(0);
  const [selected, setSelected] = useState<string[]>([]);
  const [confirm, setConfirm] = useState<"selected" | "all">();
  const [flag,setFlag]=useState<MediaRemovalSelection["flag"]>("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    let current = true;
    setError(""); setRecords(undefined); setSelected([]); setConfirm(undefined);
    recordCommand<Records>(token, unknown ? "get_unknown_list_by_page" : "get_transfer_history", { page, pagenum: size, keyword }, onSessionExpired)
      .then(data => { if (current) setRecords(data); })
      .catch(error => { if (current) setError(error.message); });
    return () => { current = false; };
  }, [token, unknown, page, size, keyword, revision]);

  function navigate(nextPage: number, term = keyword) {
    onNavigate(route + "?" + new URLSearchParams({ page: String(nextPage), pagenum: String(size), s: term }));
  }
  function submit(event: FormEvent) { event.preventDefault(); navigate(1, search); }
  async function remove() {
    if (!confirm || busy) return;
    setBusy(true); setError("");
    try {
      if (confirm === "all") await recordCommand(token, "truncate_transfer_unknown", {}, onSessionExpired);
      else await recordCommand(token, "del_unknown_path", { id: selected }, onSessionExpired);
      setRevision(value => value + 1);
      navigate(1);
    } catch (error) { setError(error instanceof Error ? error.message : "清理失败"); }
    finally { setBusy(false); setConfirm(undefined); }
  }
  const pages = records && Math.max(1, Math.ceil(records.total / records.pageNum));
  return <section className="services-page">
    <h1>{unknown ? "未识别记录" : "整理历史"}</h1>
    <form onSubmit={submit}><label>{unknown ? "路径关键词" : "标题或源文件名"}<input value={search} onChange={e => setSearch(e.target.value)} /></label><button disabled={busy}>查询</button></form>
    {error && <p role="alert">{error} <button onClick={() => setRevision(value => value + 1)}>刷新记录</button></p>}
    {!records && !error && <p role="status">正在读取记录…</p>}
    {records && <><p>共 {records.total} 条 · 第 {records.currentPage} 页</p>
      {unknown ? <table><thead><tr>{admin && <th>选择</th>}<th>源路径</th><th>目标目录</th><th>整理方式</th></tr></thead><tbody>
        {records.items?.map(row => <tr key={row.idText}>{admin && <td><input type="checkbox" aria-label={"选择 " + row.path} disabled={busy || !!confirm} checked={selected.includes(row.idText)}
          onChange={e => setSelected(e.target.checked ? [...selected, row.idText] : selected.filter(id => id !== row.idText))} /></td>}<td>{row.path}</td><td>{row.to}</td><td>{row.sync_mode}</td></tr>)}
      </tbody></table> : <table><thead><tr>{admin && <th>选择</th>}<th>标题</th><th>类型</th><th>源文件</th><th>目标文件</th><th>整理方式</th><th>时间</th></tr></thead><tbody>
        {records.result?.map(row => <tr key={row.idText}>{admin && <td><input type="checkbox" checked={selected.includes(row.idText)}
        aria-label={"选择历史 " + row.idText} onChange={e=>setSelected(e.target.checked ? [...selected,row.idText] : selected.filter(id => id !== row.idText))} /></td>}<td>{row.TITLE}</td><td>{row.TYPE}</td><td>{[row.SOURCE_PATH,row.SOURCE_FILENAME].filter(Boolean).join("/")}</td><td>{[row.DEST_PATH,row.DEST_FILENAME].filter(Boolean).join("/")}</td><td>{row.MODE}</td><td>{row.DATE}</td></tr>)}
      </tbody></table>}
      <button disabled={busy || page <= 1} onClick={() => navigate(page - 1)}>上一页</button><button disabled={busy || page >= (pages || 1)} onClick={() => navigate(page + 1)}>下一页</button>
      {unknown && admin && <div><button disabled={busy || !selected.length} onClick={() => setConfirm("selected")}>移除选中记录</button> <button disabled={busy || records.total === 0 && !keyword} onClick={() => setConfirm("all")}>清空未识别记录</button></div>}
      {confirm && <section aria-label="确认清理记录"><p>{confirm === "all" ? "清空所有未识别记录，包括当前筛选范围外的记录？" : "移除所选的 " + selected.length + " 条记录？"} 源文件会保留。</p>
        <button disabled={busy} onClick={() => void remove()}>确认清理</button> <button disabled={busy} onClick={() => setConfirm(undefined)}>取消</button></section>}
    </>}
    {!unknown && admin && <><label>所选历史的文件范围 <select value={flag} onChange={e=>setFlag(e.target.value as MediaRemovalSelection["flag"])}>
      <option value="">仅历史及对应去重记录</option><option value="del_source">包含源文件</option><option value="del_dest">包含媒体库文件</option><option value="del_all">包含源文件和媒体库文件</option>
    </select></label>
    <SelectedMediaRemoval token={token} selection={{logids:selected,flag}} disabled={busy} onExpired={onSessionExpired} onChanged={()=>setRevision(n=>n+1)} /></>}
    {admin && <div>
      <button disabled={busy || selected.length !== 1} onClick={() => onNavigate("/organization?" + new URLSearchParams({action:"rename",from:route.slice(1),ids:selected[0]}))}>手动整理所选记录</button>
      <button disabled={busy || !selected.length || selected.length > 100} onClick={() => onNavigate("/organization?" + new URLSearchParams({action:"redo",from:route.slice(1),ids:selected.join(",")}))}>重新识别所选记录</button>
      {unknown && <button disabled={busy} onClick={() => onNavigate("/organization?action=custom")}>自定义识别</button>}
    </div>}
    <button onClick={() => onNavigate("/organization")}>打开整理工作区</button>
  </section>;
}
