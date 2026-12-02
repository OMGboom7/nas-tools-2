import { useState } from "react";
import { ApiError, requestSystemMaintenance } from "../api/client";

type Action = "restart" | "update";

export function SystemMaintenancePanel({ token, onSessionExpired }: { token: string; onSessionExpired: () => void }) {
  const [action, setAction] = useState<Action>();
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");

  async function submit(selected: Action) {
    setBusy(true);
    try {
      await requestSystemMaintenance(token, selected);
      setNotice(selected === "restart" ? "已提交重启请求。服务恢复后可刷新页面。" : "已提交升级请求，请稍后查看系统版本。");
    } catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "系统维护请求失败");
    } finally {
      setBusy(false);
      setAction(undefined);
    }
  }
  function select(selected: Action) {
    setNotice("");
    setAction(selected);
  }
  return <section className="service-card" aria-label="系统维护">
    <h2>系统维护</h2>
    {action ? <>
      <p>{action === "restart" ? "重启期间 NAS Tools 将短暂离线。" : "群晖套件升级完成后将重启。其他安装方式会显示更新说明。"}</p>
      <button disabled={busy} onClick={() => void submit(action)}>{action === "restart" ? "确认重启" : "确认升级"}</button>
      <button disabled={busy} onClick={() => setAction(undefined)}>取消</button>
    </> : <>
      <button onClick={() => select("restart")}>重启 NAS Tools</button>
      <button onClick={() => select("update")}>升级 NAS Tools</button>
    </>}
    {notice && <p role="status">{notice}</p>}
  </section>;
}
