import { useEffect, useState, type FormEvent } from "react";
import { ApiError, getServices, type ManagedService } from "../api/client";

type Rule = {
  id: number; name: string; enabled: number; downloader: string; downloader_name: string;
  downloader_type: string; interval: number; action: number; samedata: number; onlynastool: number;
  config: Record<string, string | number | (string | number)[] | null>;
};
type Candidate = { id: string; name: string; site: string; size: number };
type Reply = { code: number; msg?: string; detail?: Record<string, Rule>; data?: Candidate[]; review?: string; rule?: Rule; revisions?: Record<string,string> };
const actions = ["", "暂停", "移除任务并保留文件", "移除任务并删除文件"];

async function command(token: string, cmd: string, data: Record<string, unknown> = {}): Promise<Reply> {
  const response = await fetch("/do", { method: "POST", headers: { Authorization: token, "Content-Type": "application/json" }, body: JSON.stringify({ cmd, data }) });
  if (!response.ok) throw new ApiError("自动删种请求失败", response.status);
  const reply = await response.json() as Reply;
  if (reply.code !== 0) throw new Error(reply.msg || "自动删种任务操作失败");
  return reply;
}

type Props = { token: string; onSessionExpired: () => void };
export function RemovalTasks({ token, onSessionExpired }: Props) {
  const [rules, setRules] = useState<Rule[]>();
  const [revisions, setRevisions] = useState<Record<string,string>>({});
  const [clients, setClients] = useState<ManagedService[]>([]);
  const [editor, setEditor] = useState<Rule | "new">();
  const [preview, setPreview] = useState<{ rule: Rule; rows: Candidate[]; review: string }>();
  const [revision, setRevision] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  useEffect(() => {
    let current = true;
    Promise.all([command(token, "get_torrent_remove_task",{revisions:true}), getServices(token)]).then(([reply, services]) => {
      if (!current) return;
      setRevisions(reply.revisions ?? {});
      setRules(Object.values(reply.detail ?? {}).sort((a,b) => a.name.localeCompare(b.name)));
      setClients(services.downloaders.filter((d) => ["qbittorrent", "transmission"].includes(d.type.toLowerCase())));
    }).catch((e: unknown) => {
      if (!current) return;
      if (e instanceof ApiError && e.code === 401) onSessionExpired();
      else setError(e instanceof Error ? e.message : "无法加载自动删种任务");
    });
    return () => { current = false; };
  }, [token, revision, onSessionExpired]);

  async function run(work: () => Promise<void>) {
    setBusy(true); setError(""); setNotice("");
    try { await work(); }
    catch (e) {
      if (e instanceof ApiError && e.code === 401) onSessionExpired();
      else setError(e instanceof Error ? e.message : "操作失败");
    } finally { setBusy(false); }
  }
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const fields: Record<string, unknown> = {};
    new FormData(event.currentTarget).forEach((v,k) => { fields[k] = String(v); });
    if (editor && editor !== "new") { fields.tid = editor.id; fields.previous = revisions[editor.id]; }
    await run(async () => {
      await command(token,"update_torrent_remove_task",fields);
      setEditor(undefined); setPreview(undefined); setRevision((n)=>n+1); setNotice("任务已保存");
    });
  }

  return <section className="brush-schedules" aria-label="自动删种任务"><header><h2>自动删种任务</h2>
    <div><button className="secondary-button" disabled={busy} onClick={()=>{setError("");setEditor(undefined);setPreview(undefined);setRevision((n)=>n+1);}}>刷新</button> <button className="primary-button" disabled={!clients.length || busy} onClick={()=>{setEditor("new");setPreview(undefined);}}>新建任务</button></div></header>
    {error && <p role="alert">{error}</p>}{notice && <p role="status">{notice}</p>}
    {!rules && !error && <p>正在加载任务…</p>}
    {rules && !clients.length && <p>请先配置 qBittorrent 或 Transmission 下载器。</p>}
    {rules?.length===0 && <p>尚无自动删种任务。</p>}
    {rules?.map((r)=><article key={r.id} className="service-card"><h3>{r.name}</h3>
      <p>{r.downloader_name || "下载器已移除"} · {actions[r.action]} · {r.enabled && r.interval ? "每 "+r.interval+" 分钟" : "仅手动运行"}</p>
      <div className="service-toolbar"><button disabled={busy} onClick={()=>{setEditor(r);setPreview(undefined);}}>编辑</button>
      <button disabled={busy} onClick={()=>void run(async()=>{
        setPreview(undefined);setEditor(undefined);
        const result=await command(token,"get_remove_torrents",{tid:r.id,review:""});
        if (!Array.isArray(result.data) || !result.review || !result.rule) throw new Error("无法核对种子清单");
        setPreview({rule:result.rule,rows:result.data,review:result.review});
      })}>查看匹配种子</button>
      <button disabled={busy} onClick={()=>{if(window.confirm("删除自动删种规则“"+r.name+"”？")) void run(async()=>{
        await command(token,"delete_torrent_remove_task",{tid:r.id,previous:revisions[r.id]});setPreview(undefined);setEditor(undefined);setRevision((n)=>n+1);setNotice("规则已删除");
      });}}>删除规则</button></div></article>)}
    {editor && <RemovalEditor key={editor==="new"?"new":editor.id} rule={editor==="new"?undefined:editor} clients={clients}
      busy={busy} save={save} close={()=>setEditor(undefined)} />}
    {preview && <section className="service-card"><h3>{preview.rule.name} · 匹配 {preview.rows.length} 个种子</h3>
      {preview.rows.length>0 && <><ul>{preview.rows.map((c)=><li key={c.id}>{c.name} · {c.site || "未知站点"} · {(c.size/(2**30)).toFixed(2)} GB</li>)}</ul>
      <button disabled={busy} onClick={()=>{if(window.confirm("对以上 "+preview.rows.length+" 个匹配种子执行“"+actions[preview.rule.action]+"”？")) void run(async()=>{
        const selected=preview;setPreview(undefined);await command(token,"auto_remove_torrents",{tid:selected.rule.id,review:selected.review});setNotice("任务执行完毕");
      });}}>{actions[preview.rule.action]}</button></>}
      <button disabled={busy} onClick={()=>setPreview(undefined)}>收起清单</button></section>}
  </section>;
}

function RemovalEditor({rule,clients,busy,save,close}: {rule?:Rule;clients:ManagedService[];busy:boolean;save:(event:FormEvent<HTMLFormElement>)=>Promise<void>;close:()=>void}){
  const [id,setID]=useState(rule?.downloader??"");
  const cfg=rule?.config??{};
  const kind=clients.find((d)=>d.id===id)?.type.toLowerCase();
  function field(key:string,label:string,placeholder="",numeric=false) {
    const value=cfg[key];
    const raw=Array.isArray(value)?value.join(key==="size"?"-":";"):value??"";
    return <label key={key}>{label}<input name={key} type={numeric?"number":"text"} min={numeric?"0":undefined}
      step={key==="ratio"?"any":undefined} defaultValue={raw} placeholder={placeholder}/></label>;
  }
  return <form className="brush-editor" onSubmit={(e)=>void save(e)}><fieldset disabled={busy}><legend>{rule?"编辑规则":"新建规则"}</legend><div className="brush-editor__grid">
    <label>名称<input name="name" required defaultValue={rule?.name}/></label>
    <label>下载器<select name="downloader" required value={id} onChange={(e)=>setID(e.target.value)}><option value="">选择下载器</option>
      {clients.map((d)=><option value={d.id} key={d.id}>{d.name}</option>)}</select></label>
    <label>动作<select name="action" defaultValue={rule?.action??1}>{actions.slice(1).map((a,i)=><option key={a} value={i+1}>{a}</option>)}</select></label>
    <label>运行周期（分钟）<input type="number" name="interval" min="0" required defaultValue={rule?.interval??60}/></label>
    {([["enabled","定时执行",rule?.enabled??0],["samedata","处理同名同大小的辅种",rule?.samedata??0],["onlynastool","仅管理 NAStool 添加的种子",rule?.onlynastool??1]] as const).map(([k,label,v])=>
      <label key={k}>{label}<select name={k} defaultValue={v}><option value={0}>否</option><option value={1}>是</option></select></label>)}
    {field("ratio","分享率高于","",true)}{field("seeding_time","做种超过（小时）","",true)}{field("upload_avs","平均上传低于（KB/s）","",true)}
    {field("size","种子大小范围（GB）","1-10")}{field("tags","包含全部标签","多个标签用分号分隔")}
    {field("savepath_key","保存路径匹配","正则表达式")}{field("tracker_key","Tracker 匹配","正则表达式")}
    {kind==="qbittorrent" && <>{field("qb_state","qBittorrent 状态","pausedUP;stalledUP")}{field("qb_category","分类","多个分类用分号分隔")}</>}
    {kind==="transmission" && <>{field("tr_state","Transmission 状态","seeding;stopped")}{field("tr_error_key","错误信息匹配","正则表达式")}</>}
  </div><button type="submit" className="primary-button">保存规则</button> <button type="button" onClick={close}>取消</button></fieldset></form>;
}
