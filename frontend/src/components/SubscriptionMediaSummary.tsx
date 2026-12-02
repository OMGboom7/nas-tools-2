import { useEffect, useState } from "react";
import { ApiError, getSubscriptionMediaInfo, type SubscriptionItem, type SubscriptionMediaInfo } from "../api/client";

type Props = { token: string; item: SubscriptionItem; onSessionExpired: () => void };

export function SubscriptionMediaSummary({ token, item, onSessionExpired }: Props) {
  const [open, setOpen] = useState(false);
  const [info, setInfo] = useState<SubscriptionMediaInfo | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    setInfo(null);
    setError("");
    getSubscriptionMediaInfo(token, item, controller.signal).then((value) => {
      if (!controller.signal.aborted) setInfo(value);
    }).catch((err) => {
      if (controller.signal.aborted) return;
      if (err instanceof ApiError && err.code === 401) onSessionExpired();
      else setError(err instanceof Error ? err.message : "媒体资料暂不可用");
    });
    return () => controller.abort();
  }, [open, token, item.id, item.type, item.tmdbId, item.name, item.year]);

  return <details onToggle={(event) => setOpen(event.currentTarget.open)}>
    <summary>媒体资料</summary>
    {open && (error ? <p role="alert">{error}</p> : !info ? <p role="status">正在读取资料…</p> : <>
      <h4>{info.link_url ? <a href={info.link_url} target="_blank" rel="noreferrer">{info.title}</a> : info.title}</h4>
      {info.poster_path && <img src={info.poster_path} alt="" width="96" loading="lazy" />}
      <p>{[info.release_date || info.year, Number(info.vote_average) > 0 && `${info.vote_average} 分`].filter(Boolean).join(" · ")}</p>
      {info.overview && <p>{info.overview}</p>}
      {info.seasons.length > 0 && <p>{info.seasons.map((season) => season.text).join("、")}</p>}
    </>)}
  </details>;
}
