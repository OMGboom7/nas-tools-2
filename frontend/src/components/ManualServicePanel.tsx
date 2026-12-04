import { useEffect, useState } from "react";
import { ApiError, chatDownloadTransfer, listRunnableDirectories, runSelectedDirectories, runManualService, type SyncDirectoryOption, type ChatTransferGroup, type ManualDownloadConsent, type ManualService, type ManualSyncConsent } from "../api/client";

const names: Record<ManualService, string> = {
  rssdownload: "扫描订阅 RSS",
  subscribe_search_all: "搜索全部订阅",
  sync: "目录同步",
  pttransfer: "下载文件转移",
};

const confirmations = {
  confirmRemoteExclusive: "本次同步独占远端目标，允许分步写入",
  confirmOldExecutorsStopped: "已停止其他会写入这些目录的程序",
  confirmRemoteRecoveryCopy: "允许在远端保留恢复副本并占用存储空间",
  confirmSourceRemoval: "对配置为移动的目录，允许在核验成功后移除源文件",
} satisfies Record<keyof ManualSyncConsent, string>;
const transferConfirmations = {
  confirmOldExecutorsStopped: "已停止其他下载整理程序",
  confirmPauseTasks: "移动前允许暂停仍在做种的任务",
  confirmSourceRemoval: "移动成功后允许移除已核验的源文件",
  confirmTaskRemoval: "允许移除移动完成的下载任务或 Aria2 完成记录，保留剩余文件",
  confirmExclusiveLabels: "允许更新 Transmission 标签（含移动模式下的未识别任务），标签仅由本程序写入",
  confirmRemoteExclusive: "本次整理独占远端目标",
  confirmRemoteRecoveryCopy: "允许保留远端恢复副本",
  confirmOmitted: "允许跳过未纳入整理计划的附加文件",
} satisfies Record<keyof ManualDownloadConsent, string>;
const emptyConsent: ManualDownloadConsent = { confirmPauseTasks: false, confirmTaskRemoval: false, confirmExclusiveLabels: false, confirmOmitted: false, confirmRemoteExclusive: false, confirmRemoteRecoveryCopy: false, confirmOldExecutorsStopped: false, confirmSourceRemoval: false };

export function ManualServicePanel({ token, onSessionExpired, job = null }: { token: string; onSessionExpired: () => void; job?: string | null }) {
  const [choice, setItem] = useState<ManualService>("rssdownload");
  const item = job !== null ? "pttransfer" : choice;
  const [review, setReview] = useState<ChatTransferGroup[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const [selectedOnly, setSelectedOnly] = useState(false);
  const [directories, setDirectories] = useState<SyncDirectoryOption[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  useEffect(() => {
    if (item !== "sync" || !selectedOnly) return;
    let active = true;
    setDirectories([]); setSelected([]);
    listRunnableDirectories(token).then(rows => { if (active) setDirectories(rows); }).catch(error => {
      if (!active) return;
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setMessage(error instanceof Error ? error.message : "无法读取同步目录");
    });
    return () => { active = false; };
  }, [token, item, selectedOnly, onSessionExpired]);
  const [remote, setRemote] = useState(false);
  const [consent, setConsent] = useState(emptyConsent);
  useEffect(() => {
    if (job === null) return;
    let active = true;
    setReview(null);
    setConsent(emptyConsent);
    setMessage("");
    chatDownloadTransfer(token, job).then(groups => { if (active) setReview(groups); }).catch(error => {
      if (!active) return;
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setMessage(error instanceof Error ? error.message : "无法读取待确认任务");
    });
    return () => { active = false; };
  }, [job, token, onSessionExpired]);
  function resetConsent() { setRemote(false); setConsent(emptyConsent); }
  async function run() {
    setBusy(true);
    setMessage("");
    try {
      if (job !== null) {
        await chatDownloadTransfer(token, job, consent);
        setReview(null);
      } else if (item === "sync" && selectedOnly) {
        await runSelectedDirectories(token, selected, remote ? consent : undefined);
      } else {
        await runManualService(token, item, remote || item === "pttransfer" ? consent : undefined);
      }
      resetConsent();
      setMessage(job !== null ? "已提交本次任务，结果将回复到原聊天。" : item === "sync" && selectedOnly ? `已启动 ${selected.length} 个所选目录的同步` : `已启动“${names[item]}”`);
    } catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else {
        if (item === "sync" && error instanceof ApiError && error.code === 409) setRemote(true);
        setMessage(error instanceof Error ? error.message : "服务启动失败");
      }
    } finally {
      setBusy(false);
    }
  }
  const choices = item === "pttransfer" ? transferConfirmations : confirmations;
  return <section id="manual-download-transfer" className="service-card" aria-label="手动运行服务">
    <h2>{job !== null ? "确认聊天请求的下载文件转移" : "手动运行服务"}</h2>
    {job === null && <select aria-label="选择服务" disabled={busy} value={item} onChange={e => { setSelectedOnly(false); setItem(e.target.value as ManualService); setMessage(""); resetConsent(); }}>
      {Object.entries(names).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
    </select>}
    {item === "sync" && <fieldset disabled={busy}>
      <legend>同步范围</legend>
      <label><input type="radio" checked={!selectedOnly} onChange={() => { setSelectedOnly(false); setMessage(""); resetConsent(); }} />全部已启用的目录</label>
      <label><input type="radio" checked={selectedOnly} onChange={() => { setSelectedOnly(true); setMessage(""); resetConsent(); }} />选择目录</label>
      {selectedOnly && directories.map(row => <label key={row.id}><input type="checkbox" checked={selected.includes(row.id)}
        onChange={e => { setSelected(e.target.checked ? [...selected, row.id] : selected.filter(id => id !== row.id)); setMessage(""); resetConsent(); }} />
        {row.from} → {row.to || "按媒体类型选择目标"} · {row.syncmod_name}{row.enabled ? "" : "（已停用，仅本次运行）"}</label>)}
    </fieldset>}
    {review?.map((group, i) => <div key={i}><h3>{group.name} · {group.mode}</h3><ul>{group.tasks.map(task => <li key={task}>{task}</li>)}</ul></div>)}
    <p>{job !== null ? "本次只处理聊天请求列出的任务。请核对清单并勾选所需操作。" : item === "sync" ? selectedOnly ? "按所选目录的配置处理文件。" : "按已启用目录的整理方式处理文件。" : item === "pttransfer" ? "按已启用下载器的设置整理已完成的文件，并向下载器写回结果。请勾选本次整理需要的操作。" : "匹配订阅的资源会按已保存的下载设置提交。"}</p>
    {(remote || item === "pttransfer") && <fieldset disabled={busy}>
      <legend>{item === "pttransfer" ? "本次下载整理" : "确认本次远端目录同步"}</legend>
      {(Object.entries(choices) as [keyof ManualDownloadConsent, string][]).map(([key, label]) => <label key={key}>
        <input type="checkbox" checked={consent[key]} onChange={e => setConsent({ ...consent, [key]: e.target.checked })} />
        {label}
      </label>)}
    </fieldset>}
    <button type="button" disabled={busy || (job !== null && !review?.length) || (item === "sync" && selectedOnly && !selected.length)} onClick={() => void run()}>{busy ? "启动中…" : "立即运行"}</button>
    {message && <p role="status">{message}</p>}
  </section>;
}
