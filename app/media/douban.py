import random
from threading import Lock
from time import sleep

import zhconv

import log
from app.media.doubanapi import DoubanApi, DoubanWeb
from app.media.meta import MetaInfo
from app.media.doubanapi.apiv2 import douban_subject
from app.utils import ExceptionUtils, StringUtils
from app.utils import RequestUtils
from app.utils.commons import singleton
from app.utils.types import MediaType

lock = Lock()


def get_douban_detail(doubanid, mtype=None, wait=False):
    if wait:
        sleep(round(random.uniform(10, 60), 1))
    if mtype:
        return douban_subject("movie" if mtype == MediaType.MOVIE else "tv", doubanid) or None
    return douban_subject("movie", doubanid) or douban_subject("tv", doubanid) or None


@singleton
class DouBan:
    cookie = None
    doubanapi = None
    doubanweb = None
    message = None

    def __init__(self):
        self.init_config()

    def init_config(self):
        self.doubanapi = DoubanApi()
        self.doubanweb = DoubanWeb()
        try:
            res = RequestUtils(referer="https://www.douban.com", timeout=5).get_res("https://www.douban.com/")
            if res:
                self.cookie = StringUtils.str_from_cookiejar(res.cookies)
        except Exception as err:
            ExceptionUtils.exception_traceback(err)
            log.warn(f"【Douban】获取cookie失败：{format(err)}")

    get_douban_detail = staticmethod(get_douban_detail)

    def __search_douban_id(self, metainfo):
        """
        给定名称和年份，查询一条豆瓣信息返回对应ID
        :param metainfo: 已进行识别过的媒体信息
        """
        if metainfo.year:
            year_range = [int(metainfo.year), int(metainfo.year) + 1, int(metainfo.year) - 1]
        else:
            year_range = []
        if metainfo.type == MediaType.MOVIE:
            search_res = self.doubanapi.movie_search(metainfo.title).get("items") or []
            if not search_res:
                return None
            for res in search_res:
                douban_meta = MetaInfo(title=res.get("target", {}).get("title"))
                if metainfo.title == douban_meta.get_name() \
                        and (int(res.get("target", {}).get("year")) in year_range or not year_range):
                    return res.get("target_id")
            return None
        elif metainfo.type == MediaType.TV:
            search_res = self.doubanapi.tv_search(metainfo.title).get("items") or []
            if not search_res:
                return None
            for res in search_res:
                douban_meta = MetaInfo(title=res.get("target", {}).get("title"))
                if metainfo.title == douban_meta.get_name() \
                        and (str(res.get("target", {}).get("year")) == str(metainfo.year) or not metainfo.year):
                    return res.get("target_id")
                if metainfo.title == douban_meta.get_name() \
                        and metainfo.get_season_string() == douban_meta.get_season_string():
                    return res.get("target_id")
            return search_res[0].get("target_id")

    def get_douban_info(self, metainfo):
        """
        查询附带演职人员的豆瓣信息
        :param metainfo: 已进行识别过的媒体信息
        """
        doubanid = self.__search_douban_id(metainfo)
        if not doubanid:
            return None
        if metainfo.type == MediaType.MOVIE:
            douban_info = self.doubanapi.movie_detail(doubanid)
            celebrities = self.doubanapi.movie_celebrities(doubanid)
            if douban_info and celebrities:
                douban_info["directors"] = celebrities.get("directors")
                douban_info["actors"] = celebrities.get("actors")
            return douban_info
        elif metainfo.type == MediaType.TV:
            douban_info = self.doubanapi.tv_detail(doubanid)
            celebrities = self.doubanapi.tv_celebrities(doubanid)
            if douban_info and celebrities:
                douban_info["directors"] = celebrities.get("directors")
                douban_info["actors"] = celebrities.get("actors")
            return douban_info

    def get_latest_douban_interests(self, dtype, userid, wait=False):
        """
        获取最新动态中的想看/在看/看过数据
        """
        if wait:
            time = round(random.uniform(1, 5), 1)
            log.info("【Douban】随机休眠：%s 秒" % time)
            sleep(time)
        if dtype == "do":
            web_infos = self.doubanweb.do_in_interests(userid=userid)
        elif dtype == "collect":
            web_infos = self.doubanweb.collect_in_interests(userid=userid)
        elif dtype == "wish":
            web_infos = self.doubanweb.wish_in_interests(userid=userid)
        else:
            web_infos = self.doubanweb.interests(userid=userid)
        if not web_infos:
            return []
        for web_info in web_infos:
            web_info["id"] = web_info.get("url").split("/")[-2]
        return web_infos


    def get_douban_wish(self, dtype, userid, start, wait=False):
        """
        获取豆瓣想看列表数据
        """
        if wait:
            time = round(random.uniform(1, 5), 1)
            log.info("【Douban】随机休眠：%s 秒" % time)
            sleep(time)
        if dtype == "do":
            web_infos = self.doubanweb.do(cookie=self.cookie, userid=userid, start=start)
        elif dtype == "collect":
            web_infos = self.doubanweb.collect(cookie=self.cookie, userid=userid, start=start)
        else:
            web_infos = self.doubanweb.wish(cookie=self.cookie, userid=userid, start=start)
        if not web_infos:
            return []
        for web_info in web_infos:
            web_info["id"] = web_info.get("url").split("/")[-2]
        return web_infos

    def get_user_info(self, userid, wait=False):
        if wait:
            time = round(random.uniform(1, 5), 1)
            log.info("【Douban】随机休眠：%s 秒" % time)
            sleep(time)
        return self.doubanweb.user(cookie=self.cookie, userid=userid)


    def get_media_detail_from_web(self, doubanid):
        """
        从豆瓣详情页抓紧媒体信息
        :param doubanid: 豆瓣ID
        :return: {title, year, intro, cover_url, rating{value}, episodes_count}
        """
        log.info("【Douban】正在通过网页查询豆瓣详情：%s" % doubanid)
        web_info = self.doubanweb.detail(cookie=self.cookie, doubanid=doubanid)
        if not web_info:
            return {}
        ret_media = {}
        try:
            # 标题
            title = web_info.get("title")
            if title:
                title = title
                metainfo = MetaInfo(title=title)
                if metainfo.cn_name:
                    title = metainfo.cn_name
                    # 有中文的去掉日文和韩文
                    if title and StringUtils.is_chinese(title) and " " in title:
                        titles = title.split()
                        title = titles[0]
                        for _title in titles[1:]:
                            # 忽略繁体
                            if zhconv.convert(_title, 'zh-hans') == title:
                                break
                            # 忽略日韩文
                            if not StringUtils.is_japanese(_title) \
                                    and not StringUtils.is_korean(_title):
                                title = f"{title} {_title}"
                                break
                            else:
                                break
                else:
                    title = metainfo.en_name
                if not title:
                    return None
                ret_media['title'] = title
                ret_media['season'] = metainfo.begin_season
            else:
                return None
            # 年份
            year = web_info.get("year")
            if year:
                ret_media['year'] = year[1:-1]
            # 简介
            ret_media['intro'] = "".join(
                [str(x).strip() for x in web_info.get("intro") or []])
            # 封面图
            cover_url = web_info.get("cover")
            if cover_url:
                ret_media['cover_url'] = cover_url.replace("s_ratio_poster", "m_ratio_poster")
            # 评分
            rating = web_info.get("rate")
            if rating:
                ret_media['rating'] = {"value": float(rating)}
            # 季数
            season_num = web_info.get("season_num")
            if season_num:
                ret_media['season'] = int(season_num)
            # 集数
            episode_num = web_info.get("episode_num")
            if episode_num:
                ret_media['episodes_count'] = int(episode_num)
            # IMDBID
            imdbid = web_info.get('imdb')
            if imdbid:
                ret_media['imdbid'] = str(imdbid).strip()
        except Exception as err:
            ExceptionUtils.exception_traceback(err)
        if ret_media:
            log.info("【Douban】查询到数据：%s" % ret_media.get("title"))
        else:
            log.warn("【Douban】%s 未查询到豆瓣数据：%s" % doubanid)
        return ret_media
