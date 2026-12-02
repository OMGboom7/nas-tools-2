from functools import lru_cache

import json
import subprocess

from app.media.tmdbv3api.as_obj import AsObj
from app.media.meta import MetaInfo
from app.utils import ExceptionUtils, SystemUtils, RequestUtils, IpUtils
from app.utils.types import MediaType
from config import Config, run_go_helper
from app.media.tmdbv3api import TMDbException
from version import APP_VERSION


class WebUtils:

    @staticmethod
    def get_location(ip):
        """
        根据IP址查询真实地址
        """
        if not IpUtils.is_ipv4(ip):
            return ""
        url = 'https://sp0.baidu.com/8aQDcjqpAAV3otqbppnN2DJv/api.php?co=&resource_id=6006&t=1529895387942&ie=utf8' \
              '&oe=gbk&cb=op_aladdin_callback&format=json&tn=baidu&' \
              'cb=jQuery110203920624944751099_1529894588086&_=1529894588088&query=%s' % ip
        try:
            r = RequestUtils().get_res(url)
            if r:
                r.encoding = 'gbk'
                html = r.text
                c1 = html.split('location":"')[1]
                c2 = c1.split('","')[0]
                return c2
            else:
                return ""
        except Exception as err:
            ExceptionUtils.exception_traceback(err)
            return ""

    @staticmethod
    def get_current_version():
        """
        获取当前版本号
        """
        commit_id = SystemUtils.execute('git rev-parse HEAD')
        if commit_id and len(commit_id) > 7:
            commit_id = commit_id[:7]
        return "%s %s" % (APP_VERSION, commit_id)

    @staticmethod
    def get_latest_version():
        """
        获取最新版本号
        """
        try:
            releases_update_only = True
            version_res = RequestUtils(proxies=Config().get_proxies()).get_res(
                "https://api.github.com/repos/0xforee/nas-tools/releases/latest")
            commit_res = RequestUtils(proxies=Config().get_proxies()).get_res(
                "https://api.github.com/repos/0xforee/nas-tools/commits/master")
            if version_res and commit_res:
                ver_json = version_res.json()
                commit_json = commit_res.json()
                if releases_update_only:
                    version = f"{ver_json['tag_name']}"
                else:
                    version = f"{ver_json['tag_name']} {commit_json['sha'][:7]}"
                url = ver_json["html_url"]
                return version, url
        except Exception as e:
            ExceptionUtils.exception_traceback(e)
        return None, None

    @staticmethod
    def get_mediainfo_from_id(mtype, mediaid, wait=False):
        """
        根据TMDB/豆瓣/BANGUMI获取媒体信息
        """
        if not mediaid:
            return None
        try:
            return WebUtils.search_identity("media-selector", mtype, mediaid, wait=wait)[1]
        except (OSError, ValueError, subprocess.SubprocessError):
            return None

    @staticmethod
    def search_identity(operation, mtype=None, mediaid=None, **fields):
        query = dict(fields, kind=mtype.name.lower() if mtype else "", id=str(mediaid or ""))
        payload = json.dumps(query, ensure_ascii=False).encode()
        reply = json.loads(run_go_helper("search-titles", operation, payload=payload, timeout=240))
        match = reply["media"]
        if not match:
            return reply["keyword"], None
        media = MetaInfo(title=match["original"])
        info = AsObj(**match["tmdb"])
        info["media_type"] = MediaType.MOVIE if info["media_type"] == "movie" else MediaType.TV
        media.set_tmdb_info(info)
        if match["title"]:
            media.title = match["title"]
        if match["year"]:
            media.year = match["year"]
        if media.begin_season is None:
            media.set_season(match.get("season"))
        if media.begin_episode is None:
            media.set_episode(match.get("episode"))
        if "douban_id" in match:
            media.douban_id = match["douban_id"]
        return reply["keyword"], media

    @staticmethod
    def search_media_infos(keyword, source=None, page=1, *, chat=False):
        if not keyword:
            return []
        query = {"keyword": keyword, "searchtype": source or "", "page": int(page)}
        try:
            return json.loads(run_go_helper("search-titles", "catalog-chat" if chat else "catalog",
                                            payload=json.dumps(query, ensure_ascii=False).encode(), timeout=75))
        except (OSError, ValueError, subprocess.SubprocessError):
            raise TMDbException("影视词条查询暂不可用") from None

    @staticmethod
    def get_page_range(current_page, total_page):
        """
        计算分页范围
        """
        if total_page <= 5:
            StartPage = 1
            EndPage = total_page
        else:
            if current_page <= 3:
                StartPage = 1
                EndPage = 5
            elif current_page >= total_page - 2:
                StartPage = total_page - 4
                EndPage = total_page
            else:
                StartPage = current_page - 2
                if total_page > current_page + 2:
                    EndPage = current_page + 2
                else:
                    EndPage = total_page
        return range(StartPage, EndPage + 1)

    @staticmethod
    @lru_cache(maxsize=128)
    def request_cache(url):
        """
        带缓存的请求
        """
        if url.find('douban'):
            ret = RequestUtils(referer="https://movie.douban.com").get_res(url)
        else:
            ret = RequestUtils().get_res(url)
        if ret:
            return ret.content
        
        # 避免 lru 缓存失败的情况，exception 不会被缓存
        raise Exception('request failed')
