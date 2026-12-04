import { useEffect, useState, type FormEvent } from "react";
import { ApiError } from "../api/client";
import "./UsersPage.css";

type Account = { accountId: string; name: string; pris: string[] };

async function command<T>(token: string, cmd: string, data: object = {}): Promise<T> {
  const response = await fetch("/do", {
    method: "POST", headers: { Authorization: token, "Content-Type": "application/json" },
    body: JSON.stringify({ cmd, data }),
  });
  const result = await response.json();
  if (!response.ok || result.code !== 0) throw new ApiError(result.message || "账户操作失败", response.status);
  return result;
}

export function UsersPage({ token, onExpired }: { token: string; onExpired: () => void }) {
  const [accounts, setAccounts] = useState<Account[]>();
  const [menus, setMenus] = useState<string[]>([]);
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [permissions, setPermissions] = useState<string[]>([]);
  const [removing, setRemoving] = useState<Account>();
  const [busy, setBusy] = useState(false);
  const [revision, setRevision] = useState(0);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  useEffect(() => {
    let active = true;
    setAccounts(undefined);
    setError("");
    Promise.all([command<{result: Account[]}>(token, "get_users"), command<{menus: string[]}>(token, "get_top_menus")])
      .then(([users, choices]) => {
        if (active) { setAccounts(users.result); setMenus(choices.menus); }
      })
      .catch(reason => {
        if (!active) return;
        if (reason instanceof ApiError && reason.code === 401) onExpired();
        else setError(reason instanceof Error ? reason.message : "无法读取账户");
      });
    return () => { active = false; };
  }, [token, revision, onExpired]);

  async function change(remove?: Account) {
    setBusy(true); setError(""); setNotice("");
    try {
      await command(token, "user_manager", remove ? { oper: "del", name: remove.name, id: remove.accountId } :
        { oper: "add", name, password, pris: permissions });
      setNotice(remove ? "已删除 " + remove.name : "已添加 " + name);
      if (!remove) { setName(""); setPassword(""); setPermissions([]); }
      setRemoving(undefined);
      setRevision(value => value + 1);
    } catch (reason) {
      if (reason instanceof ApiError && reason.code === 401) onExpired();
      else setError(reason instanceof Error ? reason.message : "账户操作失败");
    } finally { setBusy(false); }
  }
  function add(event: FormEvent) { event.preventDefault(); void change(); }
  return <section className="users-page">
    <h1>用户管理</h1>
    {error && <p role="alert">{error} <button onClick={() => setRevision(value => value + 1)}>刷新</button></p>}
    {notice && <p role="status">{notice}</p>}
    {accounts ? <>
      <h2>普通账户</h2>
      {accounts.length ? <ul>{accounts.map(user => <li key={user.accountId}>
        <div><strong>{user.name}</strong><small>{user.pris.join("、") || "无菜单权限"}</small></div>
        {removing?.accountId === user.accountId ? <span>确认删除 {user.name}？
          <button disabled={busy} onClick={() => void change(user)}>确认删除</button>
          <button disabled={busy} onClick={() => setRemoving(undefined)}>取消</button>
        </span> : <button disabled={busy} onClick={() => setRemoving(user)}>删除</button>}
      </li>)}</ul> : <p>暂无普通账户。</p>}
      <h2>添加用户</h2>
      <form onSubmit={add}><fieldset disabled={busy}>
        <label>用户名<input required maxLength={128} value={name} onChange={e => setName(e.target.value)} autoComplete="off" /></label>
        <label>密码<input required type="password" minLength={8} maxLength={1024} value={password} onChange={e => setPassword(e.target.value)} autoComplete="new-password" /></label>
        <fieldset><legend>菜单权限</legend>{menus.map(menu => <label key={menu}>
          <input type="checkbox" checked={permissions.includes(menu)} onChange={e => setPermissions(e.target.checked ? [...permissions, menu] : permissions.filter(p => p !== menu))} />{menu}
        </label>)}</fieldset>
        <button type="submit">添加用户</button>
      </fieldset></form>
    </> : !error && <p role="status">正在读取账户…</p>}
  </section>;
}
