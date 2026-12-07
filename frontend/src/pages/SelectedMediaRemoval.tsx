import { useState } from "react";
import { ApiError } from "../api/client";
import { selectClassicRemoval, type ClassicRemoval, type RemovalScope } from "../api/mediaRemoval";
import { MediaRemovalManager } from "./MediaRemovalManager";

type Props = { token:string; selection:ClassicRemoval; onExpired:()=>void; onChanged:()=>void; disabled:boolean };

export function SelectedMediaRemoval({token,selection,onExpired,onChanged,disabled}:Props) {
  const [review,setReview] = useState<RemovalScope>();
  const [loading,setLoading] = useState(false);
  const [error,setError] = useState("");
  const count = "files" in selection ? selection.files.length : selection.logids.length;
  async function open() {
    setLoading(true); setError("");
    try { setReview(await selectClassicRemoval(token,selection)); }
    catch (e) {
      if (e instanceof ApiError && e.code === 401) onExpired();
      else setError(e instanceof Error ? e.message : "无法打开删除审核");
    } finally { setLoading(false); }
  }
  return <section aria-label="所选项目的删除审核">
    {!review && <button type="button" disabled={disabled || loading || !count} onClick={() => void open()}>审核所选 {count} 项的删除范围</button>}
    {error && <p role="alert">{error}</p>}
    {review && <MediaRemovalManager token={token} enabled onSessionExpired={onExpired} onChanged={onChanged} initialScope={review} onDismiss={()=>setReview(undefined)} />}
  </section>;
}
