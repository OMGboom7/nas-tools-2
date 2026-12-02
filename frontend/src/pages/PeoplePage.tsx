import { useEffect, useState } from "react";
import { ApiError, getPeople, type PersonResult } from "../api/client";

type Props = {
  token: string;
  query: URLSearchParams;
  onSessionExpired: () => void;
};

export function PeoplePage({ token, query, onSessionExpired }: Props) {
  const id = query.get("tmdbid") || "";
  const keyword = query.get("keyword") || "";
  const kind = query.get("type") || "ALL";
  const [people, setPeople] = useState<PersonResult[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!id && !keyword) return;
    const controller = new AbortController();
    getPeople(token, id, kind, keyword, controller.signal).then((rows) => {
      if (!controller.signal.aborted) setPeople(rows);
    }).catch((err) => {
      if (controller.signal.aborted) return;
      if (err instanceof ApiError && err.code === 401) onSessionExpired();
      else setError(err instanceof Error ? err.message : "人物资料暂时无法读取");
    });
    return () => controller.abort();
  }, [token, id, kind, keyword]);

  return <section className="content-section">
    <h1>{id ? (query.get("subtitle") || "") + "演员表" : "演员搜索"}</h1>
    <form action="/discovery_person" method="get">
      <label>演员姓名 <input type="search" name="keyword" defaultValue={keyword} required /></label>
      <button type="submit">搜索</button>
    </form>
    {error && <p role="alert">{error}</p>}
    {(id || keyword) && !people && !error && <p role="status">正在读取演员资料…</p>}
    {people && !people.length && <p>没有找到演员。</p>}
    {people && <div className="media-detail-people">{people.map((person, index) => {
      const params = new URLSearchParams({ subtype: "person", personid: String(person.id), type: ["MOV", "TV"].includes(kind) ? kind : "ALL", subtitle: person.name });
      return <article key={index}><a href={"/recommend?" + params.toString()}>
        {person.image && <img src={person.image} alt="" loading="lazy" />}
        <strong>{person.name}</strong>
      </a>{person.role && <small>{person.role}</small>}</article>;
    })}</div>}
  </section>;
}
