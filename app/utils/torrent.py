import json
import os
import re
import subprocess
import tempfile
from pathlib import Path
from urllib.parse import urlparse

from app.utils import StringUtils
from app.utils.mteam_utils import MteamUtils
from config import Config, run_go_helper


class Torrent:
    _torrent_temp_path = None

    def __init__(self):
        self._torrent_temp_path = Config().get_temp_path()
        if not os.path.exists(self._torrent_temp_path):
            os.makedirs(self._torrent_temp_path, exist_ok=True)

    def get_torrent_info(self, url, cookie=None, ua=None, referer=None, proxy=False):
        """
        把种子下载到本地，返回种子内容
        :param url: 种子链接
        :param cookie: 站点Cookie
        :param ua: 站点UserAgent
        :param referer: 关联地址，有的网站需要这个否则无法下载
        :param proxy: 是否使用内置代理
        :return: 种子保存路径、种子内容、种子文件列表主目录、种子文件列表、错误信息
        """
        if not url:
            return None, None, "", [], "URL为空"
        if url.startswith("magnet:"):
            return None, url, "", [], "磁力链接"
        try:
            return self._download(url, cookie, ua, referer, proxy)
        except (OSError, ValueError, subprocess.SubprocessError):
            return None, None, "", [], "读取或解析种子文件失败"

    def save_torrent_file(self, url, cookie=None, ua=None, referer=None, proxy=False):
        path, content, _, _, error = self.get_torrent_info(url, cookie, ua, referer, proxy)
        return path, content, error

    def _download(self, url, cookie, ua, referer, proxy):
        try:
            host = (urlparse(url).hostname or "").lower()
        except ValueError:
            return None, None, "", [], "种子链接无效"
        if host in ("kp.m-team.info", "api.m-team.info", "m-team.cc", "m-team.io") or host.endswith((".m-team.cc", ".m-team.io")):
            path, content, message = self.__download_mteam(url, ua, proxy)
            if not path:
                return None, content, "", [], message
            folder, names = self._layout(content)
            return path, content, folder, names, ""
        if isinstance(cookie, dict):
            cookie = "; ".join(f"{name}={value}" for name, value in cookie.items())
        headers = ua if isinstance(ua, dict) else None
        query = {"url": url, "cookie": cookie or "", "ua": ua if isinstance(ua, str) else Config().get_ua(),
                 "headers": headers,
                 "referer": referer or "", "proxies": Config().get_proxies() if proxy else None,
                 "directory": os.path.abspath(self._torrent_temp_path)}
        result = json.loads(run_go_helper("site-torrent", payload=json.dumps(query).encode(), timeout=90))
        if result.get("magnet"):
            return None, result["magnet"], "", [], "磁力链接"
        if result.get("status") == 429:
            return None, None, "", [], "触发站点流控，请稍后重试"
        if "status" in result:
            return None, None, "", [], f"下载种子出错，状态码：{result['status']}"
        return result["path"], self._read_bytes(result["path"]), result.get("folder", ""), result["files"], ""

    def __download_mteam(self, url, ua, proxy):
        try:
            path = urlparse(url).path
            key = MteamUtils.get_api_key(url) if path.startswith("/detail/") else None
            proxy_url = (Config().get_proxies() or {}).get("https") if proxy else None
            if proxy and not proxy_url:
                return None, None, "未配置站点代理"
            query = {"url": url, "key": key, "ua": ua or Config().get_ua(),
                     "proxy": proxy_url, "directory": os.path.abspath(self._torrent_temp_path)}
            result = json.loads(run_go_helper("mteam-download", payload=json.dumps(query).encode(), timeout=45))
            if result.get("magnet"):
                return None, result["magnet"], "磁力链接"
            if result.get("status") == 429:
                return None, None, "触发站点流控，请稍后重试"
            if "status" in result:
                return None, None, f"下载种子出错，状态码：{result['status']}"
            file_path = result["path"]
            return file_path, self._read_bytes(file_path), ""
        except (KeyError, OSError, ValueError, subprocess.SubprocessError):
            return None, None, "M-Team 种子下载失败"

    @staticmethod
    def _read_bytes(path):
        with open(path, "rb") as source:
            content = source.read((8 << 20) + 1)
        if len(content) > 8 << 20:
            raise ValueError("种子文件过大")
        return content

    @staticmethod
    def _layout(content):
        layout = json.loads(run_go_helper("torrent-metadata", "layout", payload=content))
        return layout["folder"], layout["files"]

    @staticmethod
    def _save_content(directory, filename, content):
        name = Path(filename).name
        if not name or name in (".", "..") or re.search(r'[\x00-\x1f<>:"/\\|?*]', name) or len(name.encode()) > 200:
            name = "download.torrent"
        if not name.lower().endswith(".torrent"):
            name += ".torrent"
        path = os.path.join(directory, name)
        try:
            target = os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "wb")
        except FileExistsError:
            target = tempfile.NamedTemporaryFile(dir=directory, prefix=name[:-8] + "-", suffix=".torrent", delete=False)
            path = target.name
        try:
            with target:
                target.write(content)
        except OSError:
            os.unlink(path)
            raise
        return path

    @staticmethod
    def get_torrent_files(path):
        _, folder, files, error = Torrent.read_torrent_content(path)
        return folder, files, error

    @staticmethod
    def read_torrent_content(path):
        if not path:
            return None, "", [], "种子文件不存在"
        try:
            content = Torrent._read_bytes(path)
            folder, files = Torrent._layout(content)
            return content, folder, files, ""
        except (OSError, ValueError, subprocess.SubprocessError):
            return None, "", [], "读取或解析种子文件失败"

    @staticmethod
    def get_intersection_episodes(target, source, title):
        """Keep only episodes missing from both the library and the subscription."""
        if title not in target:
            if source and source.get(title):
                target[title] = source[title]
            return target
        query = {"target": target[title], "library": (source or {}).get(title, [])}
        missing = json.loads(run_go_helper("batch-intersection", payload=json.dumps(query).encode()))
        if missing:
            target[title] = missing
        else:
            target.pop(title, None)
        return target

    @staticmethod
    def magent2torrent(url, path, timeout=20):
        try:
            seconds = min(45, int(timeout))
            query = json.dumps({"magnet": url, "seconds": seconds}).encode()
            raw = run_go_helper("torrent-metadata", "resolve", payload=query, timeout=max(seconds, 1) + 5)
            folder, files = Torrent._layout(raw)
            return Torrent._save_content(path, folder or files[0], raw), ""
        except (OSError, ValueError, TypeError, subprocess.SubprocessError):
            return None, "无法获取磁力链接元数据"

    @staticmethod
    def binary_data_to_magnet_link(binary_data):
        try:
            return run_go_helper("torrent-metadata", "magnet", payload=binary_data).decode()
        except (OSError, ValueError, subprocess.SubprocessError):
            return None

    @staticmethod
    def is_magnet(link):
        """
        判断是否是磁力
        """
        return link.lower().startswith(("magnet:?xt=urn:btih:", "magnet:?xt=urn:btmh:"))

    @staticmethod        
    def maybe_torrent_url(link):
        """
        判断是否可能是种子url
        """
        try:
            parsed = urlparse(link)
            return bool(parsed.netloc) and parsed.scheme in ['http', 'https', 'ftp']
        except Exception as err:
            return False

    @staticmethod
    def format_enclosure(link):
        """
        格式化一个链接
        如果是磁力链接或者为私有PT站点则直接返回
        如果不是磁力链接看是否是种子链接，如果是则下载种子后转换为磁力链接
        """
        if not StringUtils.is_string_and_not_empty(link):
            return None
        if Torrent.is_magnet(link):
            return link
        if not Torrent.maybe_torrent_url(link):
            return None

        _, torrent_content, _, _, retmsg = Torrent().get_torrent_info(link)
        if not torrent_content:
            print(f"下载种子文件出错: {retmsg}")
            return None
        return torrent_content
