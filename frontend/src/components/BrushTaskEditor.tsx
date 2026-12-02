import { useEffect, useRef, useState, type FormEvent } from "react";
import { ApiError, createBrushTask, getBrushOptions, type BrushEditorOptions } from "../api/client";

type Props = { token: string; onSessionExpired: () => void; onCreated: (name: string) => void; onClose: () => void };

function NumericField({ name, label, step = "1" }: { name: string; label: string; step?: string }) {
  return <label>{label}<input type="number" min="0" step={step} name={name} /></label>;
}

function SelectionRule({ name, label }: { name: string; label: string }) {
  const [op, setOp] = useState("");
  return <div className="brush-editor__rule">
    <label>{label}<select name={name + "_op"} value={op} onChange={(e) => setOp(e.target.value)}>
      <option value="">不限</option><option value="gt">大于</option><option value="lt">小于</option><option value="bw">介于</option>
    </select></label>
    {op && <input key={op} required name={name} aria-label={label + "数值"} placeholder={op === "bw" ? "下限,上限" : "数值"} />}
  </div>;
}

const removals = [
  ["seedtime", "做种超过（小时）"], ["seedratio", "分享率超过"], ["seedsize", "上传超过（GB）"],
  ["dltime", "未完成下载超过（小时）"], ["avg_upspeed", "平均上传低于（KB/s）"], ["iatime", "未活动超过（小时）"],
];

export function BrushTaskEditor({ token, onSessionExpired, onCreated, onClose }: Props) {
  const [options, setOptions] = useState<BrushEditorOptions>();
  const [siteId, setSiteId] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const submission = useRef({ fields: "", key: "", pending: false });

  useEffect(() => {
    let current = true;
    getBrushOptions(token).then((data) => { if (current) setOptions(data); }).catch((reason: unknown) => {
      if (!current) return;
      if (reason instanceof ApiError && reason.code === 401) onSessionExpired();
      else setError(reason instanceof Error ? reason.message : "无法读取站点和下载器");
    });
    return () => { current = false; };
  }, [token, onSessionExpired]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (submission.current.pending) return;
    const fields: Record<string, string> = {};
    new FormData(event.currentTarget).forEach((v, k) => { fields[k] = String(v); });
    for (const name of ["torrent_size", "peercount", "pubdate"]) {
      fields[name] = (fields[name + "_op"] || "") + "#" + (fields[name] || "");
      delete fields[name + "_op"];
    }
    for (const [name] of removals) {
      fields[name] = fields[name] ? (name === "avg_upspeed" ? "lt#" : "gt#") + fields[name] : "#";
    }
    const snapshot = JSON.stringify(fields);
    if (submission.current.fields !== snapshot) {
      const key = Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, "0")).join("");
      submission.current = { fields: snapshot, key, pending: false };
    }
    submission.current.pending = true;
    setBusy(true); setError("");
    try {
      await createBrushTask(token, submission.current.key, fields);
      onCreated(fields.name);
    } catch (reason) {
      if (reason instanceof ApiError && reason.code === 401) onSessionExpired();
      else setError(reason instanceof Error ? reason.message : "无法新建刷流任务");
    } finally {
      submission.current.pending = false;
      setBusy(false);
    }
  }

  const unavailable = !options ? "" : !options.sites.length ? "请先在站点配置中开启刷流，并填写 RSS 地址和 Cookie。"
    : !options.eligible ? "加入站点须满一个月才能新建刷流任务。" : !options.downloaders.length ? "请先配置下载器。" : "";
  const promotions = options?.sites.find((site) => site.id === siteId)?.promotions || [];
  return <section className="brush-editor" aria-label="新建刷流任务">
    <header><h3>新建刷流任务</h3><button type="button" className="secondary-button" disabled={busy} onClick={onClose}>关闭</button></header>
    {error && <p role="alert">{error}</p>}
    {!options && !error && <p>正在读取站点和下载器…</p>}
    {unavailable && <p role="status">{unavailable}</p>}
    {options && !unavailable && <form onSubmit={submit}><fieldset disabled={busy}>
      <div className="brush-editor__grid">
        <label>任务名称<input required name="name" /></label>
        <label>站点<select name="site" required value={siteId} onChange={(e) => setSiteId(e.target.value)}>
          <option value="">选择站点</option>{options.sites.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
        </select></label>
        <label>下载器<select name="downloader" required defaultValue=""><option value="">选择下载器</option>
          {options.downloaders.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}</select></label>
        <label>扫描周期<input name="interval" placeholder="分钟数或五字段 Cron，留空仅手动运行" /></label>
        <label>运行状态<select name="state" defaultValue="N"><option value="N">完全停止</option><option value="Y">正常运行</option><option value="S">停止新增，继续维护</option></select></label>
      </div>
      <details><summary>下载设置与通知</summary><div className="brush-editor__grid">
        <label>自定义 RSS 地址<input type="url" name="rssurl" placeholder="留空使用站点 RSS" /></label>
        <label>保存目录<input name="savepath" placeholder="留空使用下载器目录" /></label>
        <label>标签<input name="label" placeholder="多个标签用逗号分隔" /></label>
        <NumericField name="totalsize" label="保种体积上限（GB）" step="any" />
        <NumericField name="up_limit" label="停止新增的上传速度（KB/s）" /><NumericField name="dl_limit" label="停止新增的下载速度（KB/s）" />
        <NumericField name="upspeed" label="种子上传限速（KB/s）" /><NumericField name="downspeed" label="种子下载限速（KB/s）" />
        {[["transfer","转移到媒体库"],["sendmessage","消息推送"],["free_limit_speed","限免到期下载限速"],["free_ddl_delete","限免到期删种"]].map(([key,label]) =>
          <label className="brush-editor__check" key={key}><input type="checkbox" name={key} value="Y" />{label}</label>)}
      </div></details>
      <details><summary>选种规则</summary><div className="brush-editor__grid">
        <label>促销类型<select name="free" key={"free-" + siteId}><option value="">全部</option>{promotions.includes("FREE") && <option value="FREE">免费</option>}{promotions.includes("2XFREE") && <option value="2XFREE">双倍免费</option>}</select></label>
        <label>HR 种子<select name="hr" key={"hr-" + siteId}><option value="">全部</option>{promotions.includes("HR") && <option value="HR">排除 HR</option>}</select></label>
        <label>标题包含<input name="include" placeholder="关键词或正则表达式" /></label><label>标题排除<input name="exclude" placeholder="关键词或正则表达式" /></label>
        <NumericField name="dlcount" label="任务同时下载数" /><NumericField name="current_site_count" label="站点任务总数上限" /><NumericField name="current_site_dlcount" label="站点同时下载数上限" />
        <SelectionRule name="torrent_size" label="种子大小（GB）" /><SelectionRule name="peercount" label="做种人数" /><SelectionRule name="pubdate" label="发布时长（小时）" />
      </div></details>
      <details><summary>删种条件</summary><div className="brush-editor__grid">
        {removals.map(([name,label]) => <NumericField key={name} name={name} label={label} step="any" />)}
      </div></details>
      <details><summary>部分下载</summary><div className="brush-editor__grid">
        <label>种子大小分界（GB）<input name="frac_before_range" placeholder="0,10,100" /></label>
        <label>各区间下载比例<input name="frac_before_percent" placeholder="1,0.5,0.25" /></label>
        <label>最终下载量范围（GB）<input name="frac_after_range" placeholder="10,100" /></label>
      </div></details>
      <button type="submit" className="primary-button">{busy ? "正在创建…" : "创建任务"}</button>
    </fieldset></form>}
  </section>;
}
