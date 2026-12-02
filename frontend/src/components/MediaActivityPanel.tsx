import { useEffect, useState } from "react";
import { ApiError, getMediaActivity, type MediaActivity } from "../api/client";

export function MediaActivityPanel({token, onSessionExpired}: {token: string; onSessionExpired: () => void}) {
  const [open, setOpen] = useState(false);
  const [version, setVersion] = useState(0);
  const [items, setItems] = useState<MediaActivity[]>();
  const [error, setError] = useState("");
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    setItems(undefined); setError("");
    getMediaActivity(token,controller.signal).then(rows => {
      if (!controller.signal.aborted) setItems(rows);
    }).catch((e:unknown) => {
      if (controller.signal.aborted) return;
      if (e instanceof ApiError && e.code === 401) onSessionExpired();
      else setError("无法读取播放记录，请检查媒体服务器连接。");
    });
    return () => controller.abort();
  }, [token, open, version, onSessionExpired]);

  return <section className="content-section" aria-label="播放记录">
    <div className="section-heading"><h2>播放记录</h2>
      <div>{open && <button className="text-button" type="button" onClick={() => setVersion(v=>v+1)}>刷新</button>}
        <button className="text-button" type="button" aria-expanded={open} onClick={() => setOpen(v=>!v)}>{open ? "收起记录" : "查看记录"}</button></div>
    </div>
    {open && (error ? <p role="alert">{error}</p> : !items ? <p role="status">正在读取播放记录…</p> :
      items.length===0 ? <p>暂无播放记录。</p> : <ul className="media-activity-list">{items.map((item,index)=>
        <li key={index}><span>{item.type==="LG" ? "登录" : "播放"}</span><strong>{item.event}</strong><time>{item.date}</time></li>)}</ul>)}
  </section>;
}
