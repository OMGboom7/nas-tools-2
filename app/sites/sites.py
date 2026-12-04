import json
import subprocess

import log
from app.sites.site_userinfo import read_site_statistics
from app.utils import StringUtils
from config import Config, run_go_helper


def site_management(action, data=None):
    try:
        raw = run_go_helper("site-management", Config().get_user_sites_bin_path(), action,
                            payload=json.dumps(data or {}).encode(), timeout=40)
        return json.loads(raw)
    except (OSError, ValueError, subprocess.SubprocessError):
        return {"code": -1, "msg": "站点管理服务不可用"}


class Sites:
    def get_sites(self, siteid=None, siteurl=None, siteids=None, rss=False, brush=False, statistic=False):
        options = {} if siteid or siteurl else {"rss": rss, "brush": brush, "statistic": statistic}
        rows = site_management("get_sites", options)["sites"]
        if siteid:
            return next((row for row in rows if row["id"] == int(siteid)), {})
        if siteurl:
            return self._by_domain(rows).get(StringUtils.get_url_domain(siteurl), {})
        if siteids:
            return [row for row in rows if str(row["id"]) in siteids]
        return rows

    @staticmethod
    def _by_domain(rows):
        return {StringUtils.get_url_domain(row["signurl"] or row["rssurl"]): row
                for row in rows if row["signurl"] or row["rssurl"]}

    def get_sites_by_url_domain(self, url):
        return self._by_domain(self.get_sites()).get(StringUtils.get_url_domain(url))

    @staticmethod
    def check_ratelimit(site_id):
        """
        检查站点是否触发流控
        :param site_id: 站点ID
        :return: True为触发了流控，False为未触发
        """
        if site_id in (None, "", 0):
            return False
        try:
            if json.loads(run_go_helper("site-admission", str(site_id))) is True:
                return False
            log.warn(f"【Sites】站点 {site_id} 已达到访问限额")
        except (OSError, ValueError, subprocess.SubprocessError):
            log.warn(f"【Sites】无法核实站点 {site_id} 的访问限额，已跳过")
        return True

    def get_sites_by_suffix(self, suffix):
        for domain, row in self._by_domain(self.get_sites()).items():
            if ".".join(domain.split(".")[-2:]) == suffix:
                return row
        return {}

    def get_sites_by_name(self, name):
        return [row for row in self.get_sites() if row["name"] == name]

    def get_max_site_pri(self):
        return max((int(row["pri"] or 0) for row in self.get_sites()), default=0)

    def get_site_dict(self, rss=False, brush=False, statistic=False):
        return site_management("get_sites", {"basic": True, "rss": rss, "brush": brush, "statistic": statistic})["sites"]

    def get_site_names(self,
                       rss=False,
                       brush=False,
                       statistic=False):
        """
        获取站点名称
        """
        return [
            site.get("name") for site in self.get_sites(
                rss=rss,
                brush=brush,
                statistic=statistic
            )
        ]

    @staticmethod
    def get_site_favicon(site_name=None):
        result = read_site_statistics("get_site_favicon", {"name": site_name or ""})
        return result.get("icon", None if site_name else {})

    def get_site_download_setting(self, site_name=None):
        if site_name:
            return next((row["download_setting"] for row in self.get_sites_by_name(site_name)), None)

    def get_site_download_tags(self, site_name=None):
        if site_name:
            return next((row["tags"] for row in self.get_sites_by_name(site_name)), None)

    def test_connection(self, site_id):
        reply = site_management("test_site", {"id": site_id})
        return reply["code"] == 0, reply.get("msg", ""), reply.get("time", 0)

    def add_site(self, name, site_pri, rssurl=None, signurl=None, cookie=None, api_key=None, note=None, rss_uses=None):
        reply = site_management("update_site", {"site_name": name, "site_pri": site_pri,
                                "site_rssurl": rssurl, "site_signurl": signurl, "site_cookie": cookie,
                                "site_api_key": api_key, "site_note": note, "site_include": rss_uses})
        return reply["code"] == "200"

    def update_site_cookie(self, siteid, cookie, ua=None):
        return site_management("set-cookie", {"id": siteid, "cookie": cookie, "ua": ua})["code"] == 0
