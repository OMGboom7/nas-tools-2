import { useEffect, useMemo, useState } from "react";
import {
  ApiError,
  controlSubscription,
  controlSubscriptionHistory,
  getSubscriptionOptions,
  getSubscriptions,
  saveSubscription,
  type AuthSession,
  type SubscriptionHistory,
  type SubscriptionItem,
  type SubscriptionsData,
  type SubscriptionOptions,
  type SubscriptionInput,
} from "../api/client";
import { WorkspaceLayout } from "../components/WorkspaceLayout";
import { mediaDetailPath } from "../utils/mediaDetail";
import { SubscriptionMediaSummary } from "../components/SubscriptionMediaSummary";
import { SubscriptionEditor } from "../components/SubscriptionEditor";
import { FuzzySubscriptionManager } from "../components/FuzzySubscriptionManager";
import {SubscriptionEditionManager} from "../components/SubscriptionEditionManager";
import {SubscriptionFileSelectionManager} from "../components/SubscriptionFileSelectionManager";

type SubscriptionsPageProps = {
  initialType?: "MOV" | "TV" | "all";
  initialView?: "active" | "history";
  session: AuthSession;
  currentPath: string;
  onNavigate: (path: string) => void;
  onLogout: () => Promise<void>;
  onSessionExpired: () => void;
};

type PageState =
  | { kind: "loading" }
  | { kind: "ready"; data: SubscriptionsData }
  | { kind: "error"; message: string };

export function SubscriptionsPage({ initialType = "MOV", initialView = "active", session, currentPath, onNavigate, onLogout, onSessionExpired }: SubscriptionsPageProps) {
  const [state, setState] = useState<PageState>({ kind: "loading" });
  const [mediaType, setMediaType] = useState(initialType);
  const [view, setView] = useState(initialView);
  const [status, setStatus] = useState("");
  const [keyword, setKeyword] = useState("");
  const [busy, setBusy] = useState<Record<string, boolean>>({});
  const [notice, setNotice] = useState<{ kind: "success" | "error"; message: string } | null>(null);
  const [editorItem, setEditorItem] = useState<SubscriptionItem | null | undefined>(undefined);
  const [options, setOptions] = useState<SubscriptionOptions | null>(null);
  const [fuzzySelected,setFuzzySelected]=useState<{type:"MOV"|"TV";id:string;name:string}|null>(null);
  const [editionSelected,setEditionSelected]=useState<{type:"MOV"|"TV";id:string;name:string}|null>(null),[editionLookup,setEditionLookup]=useState("");
  const [fileSelectionLookup,setFileSelectionLookup]=useState("");

  async function load(showLoading = false) {
    if (showLoading) setState({ kind: "loading" });
    try {
      const data = await getSubscriptions(session.token);
      setState({ kind: "ready", data });
    } catch (error) {
      if (error instanceof ApiError && error.code === 401) {
        onSessionExpired();
        return;
      }
      setState({ kind: "error", message: error instanceof Error ? error.message : "订阅数据加载失败" });
    }
  }

  useEffect(() => { void load(true); }, [session.token]);
  useEffect(()=>{setFuzzySelected(null);setEditionSelected(null);setEditionLookup("");setFileSelectionLookup("")},[session.token]);

  const filtered = useMemo(() => {
    if (state.kind !== "ready") return { items: [] as SubscriptionItem[], history: [] as SubscriptionHistory[] };
    const query = keyword.trim().toLocaleLowerCase("zh-CN");
    return {
      items: state.data.items.filter((item) => item.type === mediaType && (!status || item.state === status)
        && (!query || `${item.name} ${item.year} ${item.season} ${item.keyword}`.toLocaleLowerCase("zh-CN").includes(query))),
      history: state.data.history.filter((item) => (mediaType === "all" || item.type === mediaType)
        && (!query || `${item.name} ${item.year} ${item.season}`.toLocaleLowerCase("zh-CN").includes(query))),
    };
  }, [state, mediaType, status, keyword]);

  async function handleItemAction(item: SubscriptionItem, action: "refresh" | "remove" | "reconcile") {
    if (action === "remove" && !window.confirm(`确定删除“${item.name}”的订阅吗？删除后将停止后续搜索。`)) return;
    await runAction(`item-${item.type}-${item.id}`, async () => {
      const result = await controlSubscription(session.token, item.type, item.id, action);
      if(result?.fileSelectionId)setFileSelectionLookup(result.fileSelectionId);
      if(result?.upgrade?.cycleId){setEditionLookup(result.upgrade.cycleId);setEditionSelected(result.completed?null:{type:item.type,id:item.id,name:item.name})}
      const message = action === "remove" ? `已删除“${item.name}”订阅`
        : action === "reconcile" ? `已核实下载器收到资源，已恢复“${item.name}”的订阅进度`
        : typeof result?.submitted !== "number" ? `已触发“${item.name}”搜索`
        : result.completed&&result.upgrade?`最高优先级 ${result.upgrade.order} 的目标已全部获得接收回执，原洗版订阅已收尾；不代表下载或入库完成`
        : result.completed ? `“${item.name}”订阅已完成，所需资源已存在或已提交下载`
        : result.upgrade?.cycleComplete?`本轮优先级 ${result.upgrade.order} 已全部获得接收回执，保留规则等待更高质量；不代表下载完成`
        : result.upgrade&&result.submitted>0?`已提交 ${result.submitted} 个同优先级洗版资源，本轮仍待 ${result.remaining.length} 集接收；不代表下载完成`
        : result.submitted > 0 ? `已提交 ${result.submitted} 个资源，继续等待剩余所需资源`
        : `“${item.name}”未找到符合条件的资源，将保留订阅`;
      setNotice({ kind: "success", message });
    });
  }

  async function handleHistoryAction(item: SubscriptionHistory, action: "redo" | "remove") {
    if (action === "remove" && !window.confirm(`确定删除“${item.name}”的订阅历史吗？`)) return;
    await runAction(`history-${item.type}-${item.id}`, async () => {
      await controlSubscriptionHistory(session.token, item.type, item.id, action);
      setNotice({ kind: "success", message: action === "redo" ? `已重新订阅“${item.name}”` : `已删除“${item.name}”历史` });
    });
  }

  async function runAction(key: string, action: () => Promise<void>) {
    setBusy((current) => ({ ...current, [key]: true }));
    setNotice(null);
    try {
      await action();
      await load();
    } catch (error) {
      if (error instanceof ApiError && error.code === 401) {
        onSessionExpired();
        return;
      }
      // An earlier resource may have been accepted before a later one failed.
      await load();
      setNotice({ kind: "error", message: error instanceof Error ? error.message : "订阅操作失败" });
    } finally {
      setBusy((current) => ({ ...current, [key]: false }));
    }
  }

  async function openEditor(item: SubscriptionItem | null) {
    setNotice(null);
    try { if (!options) setOptions(await getSubscriptionOptions(session.token)); setEditorItem(item); }
    catch (error) { setNotice({ kind: "error", message: error instanceof Error ? error.message : "编辑选项加载失败" }); }
  }

  async function handleSave(input: SubscriptionInput) {
    await saveSubscription(session.token, input); setEditorItem(undefined); setNotice({ kind: "success", message: `已保存“${input.name}”` }); await load();
  }

  return (
    <WorkspaceLayout user={session.user} currentPath={currentPath} section="订阅管理" page={view === "active" ? "订阅" : "历史"}
      onNavigate={onNavigate} onLogout={onLogout}>
      <div className="subscriptions-page">
        <header className="subscriptions-heading">
          <div><p className="eyebrow">SUBSCRIPTIONS</p><h1>订阅管理</h1><p className="summary">跟踪电影和剧集订阅，手动触发搜索，并管理已完成的记录。</p></div>
          <div className="heading-actions"><button className="secondary-button" type="button" onClick={() => onNavigate("/user_rss")}>自定义订阅</button><button className="secondary-button" type="button" onClick={() => onNavigate("/rss_calendar")}>订阅日历</button><button className="primary-button" type="button" onClick={() => void openEditor(null)}>新增订阅</button><button className="secondary-button" type="button" onClick={() => void load()} disabled={state.kind === "loading"}>刷新</button></div>
        </header>

        <div className="subscription-toolbar">
          <div className="segmented" aria-label="订阅类型">
            {view === "history" && <button type="button" className={mediaType === "all" ? "is-active" : ""} aria-pressed={mediaType === "all"} onClick={() => setMediaType("all")}>全部</button>}
            <button type="button" className={mediaType === "MOV" ? "is-active" : ""} aria-pressed={mediaType === "MOV"} onClick={() => setMediaType("MOV")}>电影</button>
            <button type="button" className={mediaType === "TV" ? "is-active" : ""} aria-pressed={mediaType === "TV"} onClick={() => setMediaType("TV")}>电视剧</button>
          </div>
          <div className="segmented" aria-label="订阅视图">
            <button type="button" className={view === "active" ? "is-active" : ""} aria-pressed={view === "active"} onClick={() => { if (mediaType === "all") setMediaType("MOV"); setView("active"); }}>进行中</button>
            <button type="button" className={view === "history" ? "is-active" : ""} aria-pressed={view === "history"} onClick={() => setView("history")}>历史</button>
          </div>
          <label className="subscription-search"><span>⌕</span><input value={keyword} onChange={(event) => setKeyword(event.target.value)} placeholder="筛选名称" aria-label="筛选订阅名称" /></label>
          {view === "active" && <select value={status} onChange={(event) => setStatus(event.target.value)} aria-label="按订阅状态筛选">
            <option value="">全部状态</option><option value="D">队列中</option><option value="S">正在搜索</option><option value="R">正在订阅</option><option value="F">完成</option>
          </select>}
        </div>

        {notice && <div className={`subscription-notice is-${notice.kind}`} role="status">{notice.message}</div>}
        <FuzzySubscriptionManager token={session.token} selected={fuzzySelected} onClose={()=>setFuzzySelected(null)} onSessionExpired={onSessionExpired} onChanged={()=>void load()}/>
        <SubscriptionEditionManager token={session.token} selected={editionSelected} lastCycleId={editionLookup} onClose={()=>setEditionSelected(null)} onSessionExpired={onSessionExpired} onChanged={()=>void load()}/>
        <SubscriptionFileSelectionManager token={session.token} lastId={fileSelectionLookup} onSessionExpired={onSessionExpired} onChanged={()=>{setNotice(null);void load()}}/>
        {state.kind === "loading" && <SubscriptionSkeleton />}
        {state.kind === "error" && <section className="empty-state"><span className="empty-state__mark">!</span><h2>订阅数据暂时不可用</h2><p>{state.message}</p><button className="secondary-button" type="button" onClick={() => void load(true)}>重新加载</button></section>}
        {state.kind === "ready" && <>
          {state.data.warnings.length > 0 && <div className="data-warning">部分订阅数据暂时不可用，刷新后会重新获取。</div>}
          {view === "active" ? (
            <section className="subscription-section">
              <div className="section-heading"><div><p className="eyebrow">ACTIVE</p><h2>{mediaType === "MOV" ? "电影订阅" : "电视剧订阅"}</h2></div><span>{filtered.items.length} 项</span></div>
              {filtered.items.length === 0 ? <div className="inline-empty">当前筛选条件下没有订阅。</div> : <div className="subscription-grid">{filtered.items.map((item) => (
                <SubscriptionCard mediaSummary={<SubscriptionMediaSummary token={session.token} item={item} onSessionExpired={onSessionExpired} />} key={`${item.type}-${item.id}`} item={item} busy={busy[`item-${item.type}-${item.id}`]} onNavigate={onNavigate} onEdit={() => void openEditor(item)} onFuzzy={()=>setFuzzySelected({type:item.type,id:item.id,name:item.name})} onEdition={()=>setEditionSelected({type:item.type,id:item.id,name:item.name})} onAction={(action) => void handleItemAction(item, action)} />
              ))}</div>}
            </section>
          ) : (
            <section className="subscription-section">
              <div className="section-heading"><div><p className="eyebrow">HISTORY</p><h2>{mediaType === "all" ? "全部订阅历史" : mediaType === "MOV" ? "电影订阅历史" : "电视剧订阅历史"}</h2></div><span>{filtered.history.length} 条</span></div>
              {filtered.history.length === 0 ? <div className="inline-empty">当前没有已完成的订阅记录。</div> : <div className="subscription-history-list">{filtered.history.map((item) => (
                <HistoryRow key={`${item.type}-${item.id}`} item={item} busy={busy[`history-${item.type}-${item.id}`]} onAction={(action) => void handleHistoryAction(item, action)} />
              ))}</div>}
            </section>
          )}
        </>}
        {editorItem !== undefined && options && <SubscriptionEditor item={editorItem || undefined} options={options} onClose={() => setEditorItem(undefined)} onSave={handleSave} />}
      </div>
    </WorkspaceLayout>
  );
}

function SubscriptionCard({ item, mediaSummary, busy, onEdit, onFuzzy, onEdition, onAction, onNavigate }: { item: SubscriptionItem; mediaSummary: React.ReactNode; busy?: boolean; onEdit: () => void; onFuzzy:()=>void;onEdition:()=>void; onAction: (action: "refresh" | "remove" | "reconcile") => void; onNavigate: (path: string) => void }) {
  const tags = [item.fuzzyMatch?"模糊 RSS":"",item.overEdition ? "洗版" : "", item.quality, item.resolution, item.releaseGroup, ...item.rssSites, ...item.searchSites].filter(Boolean);
  return <article className="subscription-card">
    <div className="subscription-art"><strong>{item.name.slice(0, 1)}</strong>{item.image && <img src={item.image} alt={`${item.name} 海报`} loading="lazy" />}</div>
    <div className="subscription-card__body">
      <div className="subscription-title"><div><h3>{item.name}</h3><p>{[item.year, item.season !== "S00" ? item.season : ""].filter(Boolean).join(" · ")}</p></div><span className={`subscription-state state-${item.state.toLowerCase()}`}>{item.stateLabel}</span></div>
      {item.type === "TV" && item.total > 0 && <><div className="subscription-progress"><span style={{ width: `${item.progress}%` }} /></div><small>{item.overEdition?"原普通记录（非本轮洗版完成）：":"已获取 "}{item.total - item.remaining}/{item.total} 集</small></>}
      {item.overEdition&&!item.fuzzyMatch&&<button type="button" disabled={busy} onClick={onEdition}>洗版轮次与回执</button>}
      {tags.length > 0 && <div className="subscription-tags">{tags.map((tag, index) => <span key={`${tag}-${index}`}>{tag}</span>)}</div>}
      {item.pendingSubmission && <small>上次提交结果待核实，请先核对下载器任务；核实不会重新提交下载。</small>}
      {mediaSummary}
      {mediaDetailPath(item.type, item.tmdbId) && <button type="button" className="text-button" onClick={() => onNavigate(mediaDetailPath(item.type, item.tmdbId)!)}>查看媒体详情与季集</button>}
      <div className="subscription-actions"><button type="button" disabled={busy} onClick={onEdit}>编辑</button>{item.fuzzyMatch?<button type="button" disabled={busy} onClick={onFuzzy}>模糊 RSS 授权与回执</button>:item.pendingSubmission ? <button type="button" disabled={busy} onClick={() => onAction("reconcile")}>{busy ? "核实中…" : "核实提交"}</button> : <button type="button" disabled={busy} onClick={() => onAction("refresh")}>{busy ? "处理中…" : "立即搜索"}</button>}<button type="button" className="is-danger" disabled={busy} onClick={() => onAction("remove")}>删除</button></div>
    </div>
  </article>;
}

function HistoryRow({ item, busy, onAction }: { item: SubscriptionHistory; busy?: boolean; onAction: (action: "redo" | "remove") => void }) {
  return <article className="subscription-history-row">
    <div className="history-art"><strong>{item.name.slice(0, 1)}</strong>{item.image && <img src={item.image} alt="" loading="lazy" />}</div>
    <div><h3>{item.name} {item.year && `(${item.year})`} {item.season}</h3><p>{item.overview || "没有简介"}</p><small>{item.finishTime || "完成时间未知"}</small></div>
    <div className="subscription-actions"><button type="button" disabled={busy} onClick={() => onAction("redo")}>{busy ? "处理中…" : "重新订阅"}</button><button type="button" className="is-danger" disabled={busy} onClick={() => onAction("remove")}>删除历史</button></div>
  </article>;
}

function SubscriptionSkeleton() {
  return <div className="subscription-skeleton"><span /><span /><span /><span /></div>;
}
