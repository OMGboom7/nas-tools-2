import { useState } from "react";
import { ApiError, runManualService, type ManualService } from "../api/client";

const names: Record<ManualService, string> = {
  rssdownload: "扫描订阅 RSS",
  subscribe_search_all: "搜索全部订阅",
  sync: "同步全部目录",
};

export function ManualServicePanel({ token, onSessionExpired }: { token: string; onSessionExpired: () => void }) {
  const [item, setItem] = useState<ManualService>("rssdownload");
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  async function run() {
    setBusy(true);
    setMessage("");
    try {
      await runManualService(token, item);
      setMessage(`已启动“${names[item]}”`);
    } catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setMessage(error instanceof Error ? error.message : "服务启动失败");
    } finally {
      setBusy(false);
    }
  }
  return <section className="service-card" aria-label="手动运行服务">
    <h2>手动运行服务</h2>
    <select aria-label="选择服务" disabled={busy} value={item} onChange={e => { setItem(e.target.value as ManualService); setMessage(""); }}>
      {Object.entries(names).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
    </select>
    <p>{item === "sync" ? "按已启用目录的整理方式处理文件。" : "匹配订阅的资源会按已保存的下载设置提交。"}</p>
    <button type="button" disabled={busy} onClick={() => void run()}>{busy ? "启动中…" : "立即运行"}</button>
    {message && <p role="status">{message}</p>}
  </section>;
}
