import json
import os
import shutil
import subprocess
from pathlib import Path
from threading import Lock
import ruamel.yaml
import re

def go_helper_path():
    helper = os.environ.get("NASTOOL_DB_BINARY")
    if not helper:
        name = "nas-tools-db.exe" if os.name == "nt" else "nas-tools-db"
        helper = Path(__file__).resolve().parent / "backend" / "bin" / name
    if not Path(helper).is_absolute():
        raise ValueError("invalid Go helper path")
    return helper


def run_go_helper(*args, payload=None, timeout=15):
    return subprocess.run([go_helper_path(), *args], input=payload, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL, check=True, timeout=timeout).stdout


def system_diagnostic(action, data=None):
    try:
        payload = json.dumps(data, ensure_ascii=False).encode()
        return json.loads(run_go_helper("system-diagnostics", action, payload=payload, timeout=16))
    except (OSError, ValueError, subprocess.SubprocessError):
        return {"code": 1, "msg": "系统诊断暂不可用"}


def account_page(action, data=None):
    try:
        payload = json.dumps(data or {}, ensure_ascii=False, allow_nan=False).encode()
        return json.loads(run_go_helper("account-page", action, payload=payload))
    except (OSError, ValueError, subprocess.SubprocessError):
        return {"code": 1, "message": "账户服务不可用"}


def indexer_page(action, data=None):
    try:
        result = run_go_helper("indexer-page", Config().get_user_sites_bin_path(), action,
                               payload=json.dumps(data or {}, ensure_ascii=False).encode(), timeout=95)
        return json.loads(result)
    except (OSError, ValueError, subprocess.SubprocessError):
        return {"code": 1, "msg": "索引器服务不可用"}


def sync_paths(action="get_sync_path", data=None):
    payload = json.dumps(data or {}, ensure_ascii=False, allow_nan=False).encode()
    return json.loads(run_go_helper("sync-paths", action, payload=payload, timeout=35))


def download_settings(action, data=None):
    try:
        payload = json.dumps(data or {}, ensure_ascii=False, allow_nan=False).encode()
        return json.loads(run_go_helper("download-settings", action, payload=payload, timeout=40 if action == "test_downloader" else 30))
    except (OSError, ValueError, subprocess.SubprocessError):
        return {"code": -1, "msg": "下载设置暂不可用"}


def rss_management(action, data=None):
    timeout = {"worker-articles": 1270, "worker-downloads": 70, "rss_article_test": 70, "list_rss_articles": 35}.get(action, 30)
    return json.loads(run_go_helper("rss-management", action, payload=json.dumps(data or {}).encode(), timeout=timeout))


def word_page(action, data=None):
    payload = json.dumps(data or {}, ensure_ascii=False, allow_nan=False).encode()
    return json.loads(run_go_helper("word-page", action, payload=payload, timeout=30))


def media_category(action, data=None):
    template = Path(__file__).resolve().parent / "config" / "default-category.yaml"
    def encode_field(value):
        # TMDB objects expose mapping methods, including nested countries and genres.
        if hasattr(value, "items"):
            return dict(value.items())
        return str(value)
    payload = json.dumps(data or {}, default=encode_field, ensure_ascii=False, allow_nan=False).encode()
    return json.loads(run_go_helper("media-category", action, str(template), payload=payload))


def category_names(media_type):
    result = media_category("get_categories", {"type": media_type})
    if result["code"]:
        raise ValueError(result["msg"])
    return result["category"]


# 种子名/文件名要素分隔字符
SPLIT_CHARS = r"\.|\s+|\(|\)|\[|]|-|\+|【|】|/|～|;|&|\||#|_|「|」|~"
# 默认User-Agent
DEFAULT_UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/98.0.4758.102 Safari/537.36"
# 收藏了的媒体的目录名，名字可以改，在Emby中点击红星则会自动将电影转移到此分类下，需要在Emby Webhook中配置用户行为通知
RMT_FAVTYPE = '精选'
# 支持的媒体文件后缀格式
RMT_MEDIAEXT = ['.mp4', '.mkv', '.ts', '.iso',
                '.rmvb', '.avi', '.mov', '.mpeg',
                '.mpg', '.wmv', '.3gp', '.asf',
                '.m4v', '.flv', '.m2ts', '.strm',
                '.tp', '.f4v']
# 支持的字幕文件后缀格式
RMT_SUBEXT = ['.srt', '.ass', '.ssa']
# 支持的音轨文件后缀格式
RMT_AUDIO_TRACK_EXT = ['.mka', '.flac', '.ape', '.wav']
# 电视剧动漫的分类genre_ids
ANIME_GENREIDS = ['16']
# 删种检查时间间隔
AUTO_REMOVE_TORRENTS_INTERVAL = 1800
# 下载文件转移检查时间间隔，
PT_TRANSFER_INTERVAL = 300
# SYNC目录同步聚合转移时间
SYNC_TRANSFER_INTERVAL = 60
# RSS队列中处理时间间隔
RSS_CHECK_INTERVAL = 300
# 刷新订阅TMDB数据的时间间隔（小时）
RSS_REFRESH_TMDB_INTERVAL = 6
# 定时刷新壁纸的间隔（小时）
REFRESH_WALLPAPER_INTERVAL = 1
# 默认背景图地址
DEFAULT_TMDB_IMAGE = 'https://s3.bmp.ovh/imgs/2022/07/10/77ef9500c851935b.webp'
# TMDB域名地址
TMDB_API_DOMAINS = ['api.themoviedb.org', 'api.tmdb.org']
TMDB_IMAGE_DOMAIN = 'image.tmdb.org'
# 添加下载时增加的标签，开始只监控NAStool添加的下载时有效
PT_TAG = "NASTOOL"
# WebDriver路径
WEBDRIVER_PATH = {
    "Docker": "/usr/lib/chromium/chromedriver",
    "Synology": "/var/packages/NASTool/target/bin/chromedriver",
    "MacOS": "/usr/local/bin/chromedriver"
}

# Xvfb虚拟显示路程
XVFB_PATH = [
    "/usr/bin/Xvfb",
    "/usr/local/bin/Xvfb"
]

# 线程锁
lock = Lock()

# 全局实例
_CONFIG = None


def singleconfig(cls):
    def _singleconfig(*args, **kwargs):
        global _CONFIG
        if not _CONFIG:
            with lock:
                _CONFIG = cls(*args, **kwargs)
        return _CONFIG

    return _singleconfig


@singleconfig
class Config(object):
    _config = {}
    _config_path = None
    _user = None

    def __init__(self):
        self._config_path = os.environ.get('NASTOOL_CONFIG')
        if not os.environ.get('TZ'):
            os.environ['TZ'] = 'Asia/Shanghai'
        self.init_config()

    def init_config(self):
        try:
            if not self._config_path:
                print("【Config】NASTOOL_CONFIG 环境变量未设置，程序无法工作，正在退出...")
                quit()
            if not os.path.exists(self._config_path):
                os.makedirs(os.path.dirname(self._config_path), exist_ok=True)
                cfg_tp_path = os.path.join(self.get_inner_config_path(), "config.yaml")
                cfg_tp_path = cfg_tp_path.replace("\\", "/")
                shutil.copy(cfg_tp_path, self._config_path)
                print("【Config】config.yaml 配置文件不存在，已将配置文件模板复制到配置目录...")
            with open(self._config_path, mode='r', encoding='utf-8') as cf:
                try:
                    # 读取配置
                    print("正在加载配置：%s" % self._config_path)
                    self._config = ruamel.yaml.YAML().load(cf)
                except Exception as e:
                    print("【Config】配置文件 config.yaml 格式出现严重错误！请检查：%s" % str(e))
                    self._config = {}
        except Exception as err:
            print("【Config】加载 config.yaml 配置出错：%s" % str(err))
            return False

    @property
    def current_user(self):
        return self._user

    @current_user.setter
    def current_user(self, user):
        self._user = user

    def get_proxies(self):
        return self.get_config('app').get("proxies")

    def get_ua(self):
        return self.get_config('app').get("user_agent") or DEFAULT_UA

    def get_config(self, node=None):
        if not node:
            return self._config
        return self._config.get(node, {})

    def save_config(self, new_cfg):
        self._config = new_cfg
        with open(self._config_path, mode='w', encoding='utf-8') as sf:
            yaml = ruamel.yaml.YAML()
            return yaml.dump(new_cfg, sf)

    def get_config_path(self):
        return os.path.dirname(self._config_path)

    def get_temp_path(self):
        return os.path.join(self.get_config_path(), "temp")

    @staticmethod
    def get_root_path():
        return os.path.dirname(os.path.realpath(__file__))

    def get_inner_config_path(self):
        return os.path.join(self.get_root_path(), "config")

    def get_script_path(self):
        return os.path.join(self.get_root_path(), "scripts", "sqls")

    def get_builtin_indexer_path(self):
        return os.path.join(self.get_root_path(), "app", "indexer", "client", "builtin.py")

    def get_user_sites_bin_path(self):
        return os.path.join(self.get_root_path(), "web", "backend", "user.sites.bin")

    def get_user_plugin_path(self):
        return os.path.join(self.get_config_path(), "plugins")

    def get_domain(self):
        domain = (self.get_config('app') or {}).get('domain')
        if domain and not domain.startswith('http'):
            domain = "http://" + domain
        if domain and str(domain).endswith("/"):
            domain = domain[:-1]
        return domain

    @staticmethod
    def get_timezone():
        return os.environ.get('TZ')

    @staticmethod
    def update_favtype(favtype):
        global RMT_FAVTYPE
        if favtype:
            RMT_FAVTYPE = favtype

    def get_tmdbapi_url(self):
        tmdb_domain = self.get_config('app').get('tmdb_domain')
        if tmdb_domain and isinstance(tmdb_domain, str):
            tmdb_domain = re.sub(r'^https?://', '', tmdb_domain)
            tmdb_domain = re.sub(r'/$', '', tmdb_domain)
        else:
            tmdb_domain = TMDB_API_DOMAINS[0]

        return f"https://{tmdb_domain}/3"

    def get_tmdbimage_proxy(self):
        proxy_on = self.get_config("app").get("tmdb_image_proxy")
        if proxy_on:
            return self.get_proxies()

        return None

    def get_tmdbimage_url(self, path, prefix="w500"):
        if not path:
            return ""
        tmdb_image_url = self.get_config("app").get("tmdb_image_url")
        if tmdb_image_url:
            return tmdb_image_url + f"/t/p/{prefix}{path}"
        return f"https://{TMDB_IMAGE_DOMAIN}/t/p/{prefix}{path}"

    def get_telegram_domain(self):
        telegram_domain = (self.get_config('laboratory') or {}).get("telegram_domain") or "https://api.telegram.org"
        if telegram_domain and telegram_domain.endswith("/"):
            telegram_domain = telegram_domain[:-1]
        return telegram_domain
