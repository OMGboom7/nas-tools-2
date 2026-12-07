import { CustomRssPage } from "./pages/CustomRssPage";
import { lazy, Suspense, useEffect, useState } from "react";
import { login, logout, type AuthSession } from "./api/client";
import { clearSession, loadSession, saveSession } from "./auth/storage";
import { PeoplePage } from "./pages/PeoplePage";
import { PersonCreditsPage } from "./pages/PersonCreditsPage";
import { DashboardPage } from "./pages/DashboardPage";
import { useWebCustomization } from "./utils/webCustomization";
import { WebCustomizationPage } from "./pages/WebCustomizationPage";
import { BasicConfigPage } from "./pages/BasicConfigPage";
import { SystemPreferences } from "./components/SystemPreferences";
import { LibraryDirectoriesPage } from "./pages/LibraryDirectoriesPage";
import { MediaCategoryPage } from "./pages/MediaCategoryPage";
import { CustomWordsPage } from "./pages/CustomWordsPage";
import { FilterRulesPage } from "./pages/FilterRulesPage";
import { DownloadsPage } from "./pages/DownloadsPage";
import { RecommendationPage, recommendationRoute } from "./pages/RecommendationPage";
import { TitleSearchPage } from "./pages/TitleSearchPage";
import { DiscoveryPage } from "./pages/DiscoveryPage";
import { LoginPage } from "./pages/LoginPage";
import { NotificationsPage } from "./pages/NotificationsPage";
import { SyncConfigManager } from "./pages/SyncConfigManager";
import { TransferRecordsPage } from "./pages/TransferRecordsPage";
import { MediaFilesPage } from "./pages/MediaFilesPage";
import { OrganizationPage } from "./pages/OrganizationPage";
import { PluginsPage } from "./pages/PluginsPage";
import { UsersPage } from "./pages/UsersPage";
import { IndexerPage } from "./pages/IndexerPage";
import { SearchPage } from "./pages/SearchPage";
import { SitesPage } from "./pages/SitesPage";
import { DownloadSettingsPage } from "./pages/DownloadSettingsPage";
import { ServicesPage } from "./pages/ServicesPage";
import { SubscriptionsPage } from "./pages/SubscriptionsPage";
import { SubscriptionCalendar } from "./components/SubscriptionCalendar";
import { ManualServicePanel } from "./components/ManualServicePanel";
import { RemovalTasks } from "./components/RemovalTasks";
import { RecognitionCachePanel } from "./components/RecognitionCachePanel";
import { SiteStatisticsPanel } from "./components/SiteStatisticsPanel";
import { SystemMessageCenter } from "./components/SystemMessageCenter";
import { WorkspaceLayout } from "./components/WorkspaceLayout";
import { parseMediaDetailPath } from "./utils/mediaDetail";

const MediaDetailPage = lazy(() => import("./pages/MediaDetailPage").then((module) => ({ default: module.MediaDetailPage })));

function currentRoute() {
  const { pathname, search } = window.location;
  const list = recommendationRoute(pathname, search);
  if (list) return list;
  if (pathname === "/services" && new URLSearchParams(search).has("chatTransfer")) return pathname + search;
  return ["/mediafile", "/resources", "/tmdbcache", "/recommend", "/discovery_person", "/organization", "/history", "/unidentification", "/rss_history"].includes(pathname) ? pathname + search : pathname;
}

export function App() {
  const [session, setSession] = useState<AuthSession | null>(() => loadSession());
  const [path, setPath] = useState(currentRoute);
  const customScriptLoaded = useWebCustomization(session?.token);

  useEffect(() => {
    const handlePopState = () => setPath(currentRoute());
    window.addEventListener("popstate", handlePopState);
    return () => window.removeEventListener("popstate", handlePopState);
  }, []);

  async function handleLogin(credentials: { username: string; password: string; remember: boolean }) {
    const nextSession = await login(credentials.username, credentials.password);
    saveSession(nextSession, credentials.remember);
    setSession(nextSession);
  }

  async function handleLogout() {
    try {
      if (session) await logout(session.token);
    } catch {
      // Local sign-out must still succeed if the legacy service is unavailable.
    } finally {
      handleSessionExpired();
    }
  }

  function handleSessionExpired() {
    clearSession();
    if (customScriptLoaded.current) window.location.reload();
    else setSession(null);
  }

  function handleNavigate(nextPath: string) {
    if (path === "/web-customization" || nextPath === "/web-customization") {
      window.location.assign(nextPath);
      return;
    }
    if (currentRoute() !== nextPath) {
      window.history.pushState({}, "", nextPath);
    }
    setPath(nextPath);
    window.scrollTo({ top: 0, behavior: "smooth" });
  }

  if (!session) return <LoginPage onLogin={handleLogin} />;
  if (path === "/users") {
    return <WorkspaceLayout user={session.user} currentPath={path} section="系统设置" page="用户管理" onNavigate={handleNavigate} onLogout={handleLogout}>
      {String(session.user.userid) === "0" ? <UsersPage token={session.token} onExpired={handleSessionExpired} /> : <p>仅管理员可以管理用户。</p>}
    </WorkspaceLayout>;
  }
  if (path === "/discovery_person" || path.startsWith("/discovery_person?")) {
    const query = new URLSearchParams(path.slice("/discovery_person".length));
    return <WorkspaceLayout user={session.user} currentPath="/discover" section="媒体" page="演员" onNavigate={handleNavigate} onLogout={handleLogout}>
      <PeoplePage key={JSON.stringify([session.token, path])} token={session.token} query={query} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path.startsWith("/recommend?")) {
    const query = new URLSearchParams(path.slice("/recommend?".length));
    if (query.get("type") === "SEARCH") {
      return <WorkspaceLayout user={session.user} currentPath="/discover" section="探索" page="影视搜索" onNavigate={handleNavigate} onLogout={handleLogout}>
        <TitleSearchPage onNavigate={handleNavigate} key={JSON.stringify([session.token, path])} token={session.token} query={query} onSessionExpired={handleSessionExpired} />
      </WorkspaceLayout>;
    }
    if (query.get("subtype") === "person") {
      return <WorkspaceLayout user={session.user} currentPath="/discover" section="媒体" page="参演作品" onNavigate={handleNavigate} onLogout={handleLogout}>
        <PersonCreditsPage key={JSON.stringify([session.token, path])} token={session.token} query={query} onNavigate={handleNavigate} onSessionExpired={handleSessionExpired} />
      </WorkspaceLayout>;
    }
    return <WorkspaceLayout user={session.user} currentPath="/discover" section="探索" page="推荐列表" onNavigate={handleNavigate} onLogout={handleLogout}>
      <RecommendationPage key={JSON.stringify([session.token, path])} token={session.token} query={query} onNavigate={handleNavigate} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  const mediaDetail = parseMediaDetailPath(path);
  if (mediaDetail) return <Suspense fallback={<p role="status">正在加载媒体详情界面…</p>}><MediaDetailPage key={`${session.user.userid}:${mediaDetail.kind}:${mediaDetail.id}`} session={session} kind={mediaDetail.kind} id={mediaDetail.id} onNavigate={handleNavigate} onLogout={handleLogout} onSessionExpired={handleSessionExpired} /></Suspense>;
  if (path === "/web-customization" && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath="/services" section="系统设置" page="网页定制" onNavigate={handleNavigate} onLogout={handleLogout}>
      <WebCustomizationPage key={session.token} token={session.token} onExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/basic" && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath="/services" section="系统设置" page="基础设置" onNavigate={handleNavigate} onLogout={handleLogout}>
      <BasicConfigPage key={session.token} token={session.token} onExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/system-preferences" && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath="/services" section="系统设置" page="系统偏好设置" onNavigate={handleNavigate} onLogout={handleLogout}>
      <SystemPreferences key={session.token} token={session.token} onExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if ((path === "/mediafile" || path.startsWith("/mediafile?")) && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath="/mediafile" section="媒体整理" page="文件管理" onNavigate={handleNavigate} onLogout={handleLogout}>
      <MediaFilesPage onNavigate={handleNavigate} key={session.token + path} initialDirectory={new URLSearchParams(path.split("?")[1]).get("dir")} token={session.token} onExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/library" && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath="/organization" section="媒体整理" page="媒体库目录" onNavigate={handleNavigate} onLogout={handleLogout}>
      <LibraryDirectoriesPage key={session.token} token={session.token} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/directorysync" && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath="/organization" section="媒体整理" page="目录同步" onNavigate={handleNavigate} onLogout={handleLogout}>
      <SyncConfigManager key={session.token} token={session.token} enabled autoLoad onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  const recordPath = path.split("?")[0];
  if (["/history", "/unidentification"].includes(recordPath) && session.user.userpris.includes("媒体整理")) {
    return <WorkspaceLayout user={session.user} currentPath="/organization" section="媒体整理" page={recordPath === "/history" ? "整理历史" : "未识别记录"} onNavigate={handleNavigate} onLogout={handleLogout}>
      <TransferRecordsPage key={JSON.stringify([path, session.user.userid])} path={path} token={session.token} admin={String(session.user.userid) === "0"} onNavigate={handleNavigate} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if ((path === "/organization" || path.startsWith("/organization?")) && session.user.userpris.includes("媒体整理")) {
    return <OrganizationPage key={path} query={path.split("?")[1]} chatRedo={new URLSearchParams(path.split("?")[1]).get("chatRedo") || ""} session={session} currentPath="/organization" onNavigate={handleNavigate}
      onLogout={handleLogout} onSessionExpired={handleSessionExpired} />;
  }
  if (path === "/search" && session.user.userpris.includes("资源搜索")) {
    return <SearchPage session={session} currentPath="/search" onNavigate={handleNavigate}
      onLogout={handleLogout} onSessionExpired={handleSessionExpired} />;
  }
  if ((path === "/downloads" || path === "/downloading") && session.user.userpris.includes("下载管理")) {
    return <DownloadsPage session={session} currentPath="/downloads" onNavigate={handleNavigate}
      onLogout={handleLogout} onSessionExpired={handleSessionExpired} />;
  }
  if (path === "/discover" && session.user.userpris.includes("探索")) {
    return <DiscoveryPage session={session} currentPath="/discover" onNavigate={handleNavigate}
      onLogout={handleLogout} onSessionExpired={handleSessionExpired} />;
  }
  if ((path === "/user_rss" || path === "/rss_parser") && session.user.userpris.includes("订阅管理")) {
    return <WorkspaceLayout user={session.user} currentPath="/subscriptions" section="订阅管理" page={path === "/rss_parser" ? "RSS 解析器" : "自定义订阅"} onNavigate={handleNavigate} onLogout={handleLogout}>
      <CustomRssPage key={path + session.token} token={session.token} admin={String(session.user.userid) === "0"} canDownload={session.user.userpris.includes("下载管理")} parsersPage={path === "/rss_parser"} onNavigate={handleNavigate} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/rss_calendar" && session.user.userpris.includes("订阅管理")) {
    return <WorkspaceLayout user={session.user} currentPath="/subscriptions" section="订阅管理" page="订阅日历"
      onNavigate={handleNavigate} onLogout={handleLogout}>
      <SubscriptionCalendar key={session.token} token={session.token} onNavigate={handleNavigate} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  const [subscriptionPath, subscriptionQuery] = path.split("?");
  if (["/subscriptions", "/movie_rss", "/tv_rss", "/rss_history"].includes(subscriptionPath) && session.user.userpris.includes("订阅管理")) {
    const historyType = new URLSearchParams(subscriptionQuery).get("t");
    const history = subscriptionPath === "/rss_history";
    const initialType = history ? (historyType === "MOV" || historyType === "TV" ? historyType : "all")
      : subscriptionPath === "/tv_rss" ? "TV" : "MOV";
    return <SubscriptionsPage key={path} initialType={initialType} initialView={history ? "history" : "active"} session={session} currentPath="/subscriptions" onNavigate={handleNavigate}
      onLogout={handleLogout} onSessionExpired={handleSessionExpired} />;
  }
  if ((path === "/tmdbcache" || path.startsWith("/tmdbcache?")) && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath="/services" section="服务" page="媒体识别缓存"
      onNavigate={handleNavigate} onLogout={handleLogout}>
      <RecognitionCachePanel key={JSON.stringify([session.token, path])} token={session.token}
        bookmark={path.slice("/tmdbcache".length)} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/torrent_remove" && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath="/downloads" section="下载管理" page="自动删种"
      onNavigate={handleNavigate} onLogout={handleLogout}>
      <RemovalTasks key={session.token} token={session.token} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/messages") {
    return <WorkspaceLayout user={session.user} currentPath={path} section="系统" page="系统消息"
      onNavigate={handleNavigate} onLogout={handleLogout}>
      <SystemMessageCenter key={session.token} token={session.token} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/statistics") {
    return <WorkspaceLayout user={session.user} currentPath={path} section="站点" page="用户统计"
      onNavigate={handleNavigate} onLogout={handleLogout}>
      <SiteStatisticsPanel key={session.token} session={session} onSessionExpired={handleSessionExpired} readOnly />
    </WorkspaceLayout>;
  }
  if ((["/sitelist", "/indexer-statistics", "/selected-indexers", "/resources"].includes(path) || path.startsWith("/resources?")) &&
      session.user.userpris.some(permission => ["站点管理", "资源搜索", "系统设置"].includes(permission))) {
    return <WorkspaceLayout user={session.user} currentPath="/sites" section="站点" page="索引器" onNavigate={handleNavigate} onLogout={handleLogout}>
      <IndexerPage key={path} token={session.token} path={path} navigate={handleNavigate} onExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if ((path === "/site" || path === "/sites") && session.user.userpris.includes("站点管理")) {
    return <SitesPage session={session} currentPath="/sites" onNavigate={handleNavigate}
      onLogout={handleLogout} onSessionExpired={handleSessionExpired} />;
  }
  if (path.startsWith("/services?") && session.user.userpris.includes("服务")) {
    const job = new URLSearchParams(path.slice("/services".length)).get("chatTransfer");
    return <WorkspaceLayout user={session.user} currentPath="/services" section="服务" page="下载文件转移" onNavigate={handleNavigate} onLogout={handleLogout}>
      {String(session.user.userid) === "0" ? <ManualServicePanel key={JSON.stringify([session.token, job])} token={session.token} job={job} onSessionExpired={handleSessionExpired} /> : <p>请使用管理员账号审核此请求。</p>}
    </WorkspaceLayout>;
  }
  const downloaderPage = path === "/downloader" && String(session.user.userid) === "0";
  if (downloaderPage || ((path === "/services" || path === "/service") && session.user.userpris.includes("服务"))) {
    return <ServicesPage key={downloaderPage ? "downloaders" : "services"} session={session} currentPath={downloaderPage ? path : "/services"} onNavigate={handleNavigate}
      onLogout={handleLogout} onSessionExpired={handleSessionExpired} />;
  }
  if (path === "/download_setting" && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath={path} section="系统设置" page="下载设置" onNavigate={handleNavigate} onLogout={handleLogout}>
      <DownloadSettingsPage key={session.token} token={session.token} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/media-category" && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath={path} section="系统设置" page="媒体分类" onNavigate={handleNavigate} onLogout={handleLogout}>
      <MediaCategoryPage key={session.token} token={session.token} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/customwords") {
    return <WorkspaceLayout user={session.user} currentPath={path} section="媒体整理" page="自定义识别词" onNavigate={handleNavigate} onLogout={handleLogout}>
      <CustomWordsPage key={session.token} token={session.token} admin={String(session.user.userid) === "0"} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if (path === "/filterrule" && String(session.user.userid) === "0") {
    return <WorkspaceLayout user={session.user} currentPath={path} section="系统设置" page="筛选规则" onNavigate={handleNavigate} onLogout={handleLogout}>
      <FilterRulesPage key={session.token} token={session.token} onSessionExpired={handleSessionExpired} />
    </WorkspaceLayout>;
  }
  if ((path === "/notifications" || path === "/notification") && session.user.userpris.includes("系统设置")) {
    return <NotificationsPage session={session} currentPath="/notifications" onNavigate={handleNavigate}
      onLogout={handleLogout} onSessionExpired={handleSessionExpired} />;
  }
  const pluginRoute = /^\/plugins(?:\/([A-Za-z][A-Za-z0-9_]{0,79}))?$/.exec(path);
  if (pluginRoute && session.user.userpris.includes("插件")) {
    return <PluginsPage session={session} currentPath="/plugins" pageID={pluginRoute[1]} onNavigate={handleNavigate}
      onLogout={handleLogout} onSessionExpired={handleSessionExpired} />;
  }
  return <DashboardPage session={session} currentPath="/" onNavigate={handleNavigate}
    onLogout={handleLogout} onSessionExpired={handleSessionExpired} />;
}
