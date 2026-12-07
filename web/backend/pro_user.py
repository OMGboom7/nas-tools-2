from flask_login import UserMixin
import json
import os
from base64 import b64decode

import log
from config import Config, account_page, system_diagnostic
from app.utils import StringUtils
from app.indexer.indexerConf import IndexerConf


SERVICE_CONF = {
    'rssdownload': {'name': '电影/电视剧订阅', 'svg': '<svg xmlns="http://www.w3.org/2000/svg" class="icon icon-tabler icon-tabler-cloud-download" width="24" height="24" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" fill="none" stroke-linecap="round" stroke-linejoin="round">\n                         <path stroke="none" d="M0 0h24v24H0z" fill="none"></path>\n                         <path d="M19 18a3.5 3.5 0 0 0 0 -7h-1a5 4.5 0 0 0 -11 -2a4.6 4.4 0 0 0 -2.1 8.4"></path>\n                         <line x1="12" y1="13" x2="12" y2="22"></line>\n                         <polyline points="9 19 12 22 15 19"></polyline>\n                    </svg>', 'color': 'blue', 'level': 2},
    'subscribe_search_all': {'name': '订阅搜索', 'svg': '<svg xmlns="http://www.w3.org/2000/svg" class="icon icon-tabler icon-tabler-search" width="24" height="24" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" fill="none" stroke-linecap="round" stroke-linejoin="round">\n                        <path stroke="none" d="M0 0h24v24H0z" fill="none"></path>\n                        <circle cx="10" cy="10" r="7"></circle>\n                        <line x1="21" y1="21" x2="15" y2="15"></line>\n                    </svg>', 'color': 'blue', 'level': 2},
    'pttransfer': {'name': '下载文件转移', 'svg': '<svg xmlns="http://www.w3.org/2000/svg" class="icon icon-tabler icon-tabler-replace" width="24" height="24" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" fill="none" stroke-linecap="round" stroke-linejoin="round">\n                         <path stroke="none" d="M0 0h24v24H0z" fill="none"></path>\n                         <rect x="3" y="3" width="6" height="6" rx="1"></rect>\n                         <rect x="15" y="15" width="6" height="6" rx="1"></rect>\n                         <path d="M21 11v-3a2 2 0 0 0 -2 -2h-6l3 3m0 -6l-3 3"></path>\n                         <path d="M3 13v3a2 2 0 0 0 2 2h6l-3 -3m0 6l3 -3"></path>\n                    </svg>', 'color': 'green', 'level': 2},
    'sync': {'name': '目录同步', 'time': '实时监控', 'svg': '<svg xmlns="http://www.w3.org/2000/svg" class="icon icon-tabler icon-tabler-refresh" width="24" height="24" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" fill="none" stroke-linecap="round" stroke-linejoin="round">\n                            <path stroke="none" d="M0 0h24v24H0z" fill="none"></path>\n                            <path d="M20 11a8.1 8.1 0 0 0 -15.5 -2m-.5 -4v4h4"></path>\n                            <path d="M4 13a8.1 8.1 0 0 0 15.5 2m.5 4v-4h-4"></path>\n                    </svg>', 'color': 'orange', 'level': 1},
    'blacklist': {'name': '清理转移缓存', 'time': '手动', 'state': 'OFF', 'svg': '<svg xmlns="http://www.w3.org/2000/svg" class="icon icon-tabler icon-tabler-eraser" width="24" height="24" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" fill="none" stroke-linecap="round" stroke-linejoin="round">\n                       <path stroke="none" d="M0 0h24v24H0z" fill="none"></path>\n                       <path d="M19 20h-10.5l-4.21 -4.3a1 1 0 0 1 0 -1.41l10 -10a1 1 0 0 1 1.41 0l5 5a1 1 0 0 1 0 1.41l-9.2 9.3"></path>\n                       <path d="M18 13.3l-6.3 -6.3"></path>\n                    </svg>', 'color': 'red', 'level': 1},
    'rsshistory': {'name': '清理RSS缓存', 'time': '手动', 'state': 'OFF', 'svg': '<svg xmlns="http://www.w3.org/2000/svg" class="icon icon-tabler icon-tabler-eraser" width="24" height="24" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" fill="none" stroke-linecap="round" stroke-linejoin="round">\n                       <path stroke="none" d="M0 0h24v24H0z" fill="none"></path>\n                       <path d="M19 20h-10.5l-4.21 -4.3a1 1 0 0 1 0 -1.41l10 -10a1 1 0 0 1 1.41 0l5 5a1 1 0 0 1 0 1.41l-9.2 9.3"></path>\n                       <path d="M18 13.3l-6.3 -6.3"></path>\n                    </svg>', 'color': 'purple', 'level': 2},
    'nametest': {'name': '名称识别测试', 'time': '', 'state': 'OFF', 'svg': '<svg xmlns="http://www.w3.org/2000/svg" class="icon icon-tabler icon-tabler-alphabet-greek" width="40" height="40" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" fill="none" stroke-linecap="round" stroke-linejoin="round">\n                       <path stroke="none" d="M0 0h24v24H0z" fill="none"></path>\n                       <path d="M10 10v7"></path>\n                       <rect x="5" y="10" width="5" height="7" rx="2"></rect>\n                       <path d="M14 20v-11a2 2 0 0 1 2 -2h1a2 2 0 0 1 2 2v1a2 2 0 0 1 -2 2a2 2 0 0 1 2 2v1a2 2 0 0 1 -2 2"></path>\n                    </svg>', 'color': 'lime', 'level': 1},
    'ruletest': {'name': '过滤规则测试', 'time': '', 'state': 'OFF', 'svg': '<svg xmlns="http://www.w3.org/2000/svg" class="icon icon-tabler icon-tabler-adjustments-horizontal" width="24" height="24" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" fill="none" stroke-linecap="round" stroke-linejoin="round">\n                       <path stroke="none" d="M0 0h24v24H0z" fill="none"></path>\n                       <circle cx="14" cy="6" r="2"></circle>\n                       <line x1="4" y1="6" x2="12" y2="6"></line>\n                       <line x1="16" y1="6" x2="20" y2="6"></line>\n                       <circle cx="8" cy="12" r="2"></circle>\n                       <line x1="4" y1="12" x2="6" y2="12"></line>\n                       <line x1="10" y1="12" x2="20" y2="12"></line>\n                       <circle cx="17" cy="18" r="2"></circle>\n                       <line x1="4" y1="18" x2="15" y2="18"></line>\n                       <line x1="19" y1="18" x2="20" y2="18"></line>\n                    </svg>', 'color': 'yellow', 'level': 2},
    'nettest': {'name': '网络连通性测试', 'time': '', 'state': 'OFF', 'svg': '<svg xmlns="http://www.w3.org/2000/svg" class="icon icon-tabler icon-tabler-network" width="40" height="40" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" fill="none" stroke-linecap="round" stroke-linejoin="round">\n                       <path stroke="none" d="M0 0h24v24H0z" fill="none"></path>\n                       <circle cx="12" cy="9" r="6"></circle>\n                       <path d="M12 3c1.333 .333 2 2.333 2 6s-.667 5.667 -2 6"></path>\n                       <path d="M12 3c-1.333 .333 -2 2.333 -2 6s.667 5.667 2 6"></path>\n                       <path d="M6 9h12"></path>\n                       <path d="M3 19h7"></path>\n                       <path d="M14 19h7"></path>\n                       <circle cx="12" cy="19" r="2"></circle>\n                       <path d="M12 15v2"></path>\n                    </svg>', 'color': 'cyan', 'level': 1},
    'backup': {'name': '备份&恢复', 'time': '', 'state': 'OFF', 'svg': '<svg t="1660720525544" class="icon" viewBox="0 0 1024 1024" version="1.1" xmlns="http://www.w3.org/2000/svg" p-id="1559" width="16" height="16">\n                        <path d="M646 1024H100A100 100 0 0 1 0 924V258a100 100 0 0 1 100-100h546a100 100 0 0 1 100 100v31a40 40 0 1 1-80 0v-31a20 20 0 0 0-20-20H100a20 20 0 0 0-20 20v666a20 20 0 0 0 20 20h546a20 20 0 0 0 20-20V713a40 40 0 0 1 80 0v211a100 100 0 0 1-100 100z" fill="#ffffff" p-id="1560"></path>\n                        <path d="M924 866H806a40 40 0 0 1 0-80h118a20 20 0 0 0 20-20V100a20 20 0 0 0-20-20H378a20 20 0 0 0-20 20v8a40 40 0 0 1-80 0v-8A100 100 0 0 1 378 0h546a100 100 0 0 1 100 100v666a100 100 0 0 1-100 100z" fill="#ffffff" p-id="1561"></path>\n                        <path d="M469 887a40 40 0 0 1-27-10L152 618a40 40 0 0 1 1-60l290-248a40 40 0 0 1 66 30v128a367 367 0 0 0 241-128l94-111a40 40 0 0 1 70 35l-26 109a430 430 0 0 1-379 332v142a40 40 0 0 1-40 40zM240 589l189 169v-91a40 40 0 0 1 40-40c144 0 269-85 323-214a447 447 0 0 1-323 137 40 40 0 0 1-40-40v-83z" fill="#ffffff" p-id="1562"></path>\n                    </svg>', 'color': 'green', 'level': 1},
    'processes': {'name': '系统进程', 'time': '', 'state': 'OFF', 'svg': '<svg xmlns="http://www.w3.org/2000/svg" class="icon icon-tabler icon-tabler-terminal-2" width="24" height="24" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" fill="none" stroke-linecap="round" stroke-linejoin="round">\n                        <path stroke="none" d="M0 0h24v24H0z" fill="none"></path>\n                        <path d="M8 9l3 3l-3 3"></path>\n                        <path d="M13 15l3 0"></path>\n                        <path d="M3 4m0 2a2 2 0 0 1 2 -2h14a2 2 0 0 1 2 2v12a2 2 0 0 1 -2 2h-14a2 2 0 0 1 -2 -2z"></path>\n                    </svg>', 'color': 'muted', 'level': 1}
}


class ProUser(UserMixin):
    """
    用户
    """
    _user_sites = {}
    _public_sites = []
    _brush_conf = {}

    def __init__(self, user=None):
        if user:
            self.id = user.get('id')
            self.admin = user.get("admin")
            self.username = user.get('name')
            self.pris = user.get('pris')
            self.level = user.get("level")
            self.search = user.get("search")
        user_sites, public_sites, brush_conf = self.__parse_users_sites(Config().get_user_sites_bin_path())
        self._user_sites = user_sites
        self._public_sites = public_sites
        self._brush_conf = brush_conf

    def verify_password(self, password):
        """
        验证密码
        """
        return account_page("verify", {"name": self.username, "password": password,
                                       "id": self.id}).get("code") == 0

    def get_id(self):
        """
        获取用户ID
        """
        return self.id

    def get_pris(self):
        """
        获取用户菜单权限
        """
        return self.pris

    def get(self, user_id):
        """
        根据用户ID获取用户实体，为 login_user 方法提供支持
        """
        if user_id is None:
            return None
        user = account_page("lookup", {"id": user_id}).get("user")
        return ProUser(user) if user else None

    def get_user(self, user_name):
        user = account_page("lookup", {"name": user_name}).get("user")
        return ProUser(user) if user else None

    def get_services(self):
        """
        获取服务
        """
        services = {key: dict(item) for key, item in SERVICE_CONF.items()}
        services["nettest"]["targets"] = system_diagnostic("network_targets").get("targets", [])
        return services

    @property
    def is_active(self):
        return True

    @is_active.setter
    def is_active(self, is_active):
        pass

    @property
    def is_anonymous(self):
        return False

    @is_anonymous.setter
    def is_anonymous(self, is_anonymous):
        pass

    @property
    def is_authenticated(self):
        return True

    @is_authenticated.setter
    def is_authenticated(self, is_authenticated):
        pass

    @property
    def public_sites(self):
        return _public_sites

    @public_sites.setter
    def public_sites(self, public_sites):
        pass

    @property
    def brush_conf(self):
        return _brush_conf

    @brush_conf.setter
    def brush_conf(self, brush_conf):
        pass

    def __parse_users_sites(self, user_sites_bin_path):
        if not os.path.exists(user_sites_bin_path):
            log.error(f"【User】用户站点索引文件不存在")
            return None
        try:
            with open(user_sites_bin_path, "rb") as f:
                base64_encoded_sites = f.read()
                decoded_sites = b64decode(base64_encoded_sites)
                decoded_sites_string = decoded_sites.decode("utf-8")
                user_sites = json.loads(decoded_sites_string)

                public_sites = []
                if "indexer" in user_sites:
                    indexer_list = user_sites.get("indexer", [])
                    if indexer_list:
                        for item in indexer_list:
                            if "public" in item:
                                public = item.get("public", False)
                                if public:
                                    public_domain = item.get("domain", "")
                                    if StringUtils.is_string_and_not_empty(public_domain):
                                        public_sites.append(public_domain)

                brush_conf = {}
                if "conf" in user_sites:
                    brush_conf = user_sites.get("conf", {})

                return user_sites, public_sites, brush_conf
        except Exception as err:
            log.error(f"【User】用户站点索引解析失败: {str(err)}")
            recovery_msg = """
----------------------------------------------------------------------------------------------------------
请检查是否曾经修改了 user.sites.bin 文件 (user.sites.bin 与官方或者其他版本不统一，不能相互覆盖)，请按照下面的方式尝试恢复:
1. 如果曾经修改: 请去 https://raw.githubusercontent.com/0xforee/nas-tools-sites/master/user.sites.bin 下载后还原
2. 如果从未修改: 请去 https://github.com/0xforee/nas-tools/issues 创建issue，并附上报错信息
----------------------------------------------------------------------------------------------------------
            """
            log.info(f"【User】\n{recovery_msg}")
            return {}, [], {}

    def get_indexer(self, 
                    url,
                    siteid=None,
                    cookie=None,
                    ua=None,
                    name=None,
                    rule=None,
                    pri=None,
                    public=None,
                    proxy=None,
                    render=None):
        if not self._user_sites or not StringUtils.is_string_and_not_empty(url):
            return None

        if not "indexer" in self._user_sites:
            return None

        indexer_list = self._user_sites.get("indexer", [])
        if not indexer_list:
            return None

        domain = StringUtils.get_url_domain(url)
        if not StringUtils.is_string_and_not_empty(domain):
            return None

        indexer = {}
        for item in indexer_list:
            if "domain" in item:
                indexer_domain = StringUtils.get_url_domain(item.get("domain", ""))
                if StringUtils.is_string_and_not_empty(indexer_domain) and domain == indexer_domain:
                    indexer = item

        if not indexer:
            return None

        return IndexerConf(datas=indexer,
                           siteid=siteid,
                           cookie=cookie,
                           name=name,
                           rule=rule,
                           public=public,
                           proxy=proxy,
                           ua=ua,
                           render=render,
                           pri=pri)

    def get_site_config(self, name=None, domain=None, siteid=None):
        if not self._user_sites or "indexer" not in self._user_sites:
            return None

        indexer_list = self._user_sites.get("indexer", [])
        if not indexer_list:
            return None

        name_lower = str(name).strip().lower() if name else None
        domain_normalized = StringUtils.get_url_domain(domain) if domain else None
        siteid_str = str(siteid) if siteid is not None else None

        for item in indexer_list:
            if siteid_str and str(item.get("id")) == siteid_str:
                return item

            if name_lower and str(item.get("name", "")).strip().lower() == name_lower:
                return item

            if domain_normalized:
                item_domain = StringUtils.get_url_domain(item.get("domain", ""))
                if item_domain and item_domain == domain_normalized:
                    return item

        return None

    def get_public_sites(self):
        if self._public_sites:
            return self._public_sites
        _, public_sites, _ = self.__parse_users_sites(Config().get_user_sites_bin_path())
        return public_sites

    def get_brush_conf(self):
        if self._brush_conf:
            return self._brush_conf
        _, _, brush_conf = self.__parse_users_sites(Config().get_user_sites_bin_path())
        return brush_conf