import { useState } from "react";
import { ApiError, runManualService, type ManualDownloadConsent, type ManualService, type ManualSyncConsent } from "../api/client";

const names: Record<ManualService, string> = {
  rssdownload: "扫描订阅 RSS",
  subscribe_search_all: "搜索全部订阅",
  sync: "同步全部目录",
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

export function ManualServicePanel({ token, onSessionExpired }: { token: string; onSessionExpired: () => void }) {
  const [item, setItem] = useState<ManualService>("rssdownload");
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const [remote, setRemote] = useState(false);
  const [consent, setConsent] = useState(emptyConsent);
  function resetConsent() { setRemote(false); setConsent(emptyConsent); }
  async function run() {
    setBusy(true);
    setMessage("");
    try {
      await runManualService(token, item, remote || item === "pttransfer" ? consent : undefined);
      resetConsent();
      setMessage(`已启动“${names[item]}”`);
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
  return <section className="service-card" aria-label="手动运行服务">
    <h2>手动运行服务</h2>
    <select aria-label="选择服务" disabled={busy} value={item} onChange={e => { setItem(e.target.value as ManualService); setMessage(""); resetConsent(); }}>
      {Object.entries(names).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
    </select>
    <p>{item === "sync" ? "按已启用目录的整理方式处理文件。" : item === "pttransfer" ? "按已启用下载器的设置整理已完成的文件，并向下载器写回结果。请勾选本次整理需要的操作。" : "匹配订阅的资源会按已保存的下载设置提交。"}</p>
    {(remote || item === "pttransfer") && <fieldset disabled={busy}>
      <legend>{item === "pttransfer" ? "本次下载整理" : "确认本次远端目录同步"}</legend>
      {(Object.entries(choices) as [keyof ManualDownloadConsent, string][]).map(([key, label]) => <label key={key}>
        <input type="checkbox" checked={consent[key]} onChange={e => setConsent({ ...consent, [key]: e.target.checked })} />
        {label}
      </label>)}
    </fieldset>}
    <button type="button" disabled={busy} onClick={() => void run()}>{busy ? "启动中…" : "立即运行"}</button>
    {message && <p role="status">{message}</p>}
  </section>;
}
