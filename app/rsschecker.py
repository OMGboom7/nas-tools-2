import json
import traceback

import jsonpath
from apscheduler.executors.pool import ThreadPoolExecutor
from apscheduler.schedulers.background import BackgroundScheduler
from apscheduler.triggers.cron import CronTrigger
from lxml import etree

import log
from app.downloader import Downloader
from app.filter import Filter, resource_filter_batch
from app.helper import DbHelper, RssHelper
from app.media import Media
from app.media.meta import MetaInfo
from app.message import Message
from app.searcher import Searcher
from app.subscribe import Subscribe
from app.utils import RequestUtils, StringUtils, ExceptionUtils
from app.utils.commons import singleton
from app.utils.types import MediaType, SearchType, RssType
from config import Config, rss_management, run_go_helper


def _rss_history(operation, **request):
    return json.loads(run_go_helper("rss-history", operation, payload=json.dumps(request).encode(), timeout=30))


def _rss_articles(items):
    return [{"title": row["title"] if isinstance(row.get("title"), str) else "",
             "year": str(row.get("year") or "")[:4],
             "enclosure": row["enclosure"] if isinstance(row.get("enclosure"), str) else ""} for row in items]


def _rss_processed(uses, articles):
    flags = []
    for offset in range(0, len(articles), 200):
        flags.extend(_rss_history("processed", uses=uses, articles=_rss_articles(articles[offset:offset + 200])))
    return flags


def _rss_download_status(taskid, articles):
    states = []
    for offset in range(0, len(articles), 200):
        request = {"id": int(taskid), "articles": _rss_articles(articles[offset:offset + 200])}
        reply = run_go_helper("classic-download", "rss-status", payload=json.dumps(request).encode(), timeout=60)
        states.extend(json.loads(reply))
    return states


@singleton
class RssChecker(object):
    message = None
    searcher = None
    filter = None
    media = None
    filterrule = None
    downloader = None
    subscribe = None
    dbhelper = None
    rsshelper = None

    _scheduler = None

    def __init__(self):
        self.init_config()

    def init_config(self):
        self.dbhelper = DbHelper()
        self.rsshelper = RssHelper()
        self.message = Message()
        self.searcher = Searcher()
        self.filter = Filter()
        self.media = Media()
        self.downloader = Downloader()
        self.subscribe = Subscribe()
        # 移除现有任务
        self.stop_service()
        self.start_service()

    def start_service(self):
        if self._scheduler and self._scheduler.running:
            return
        scheduler = BackgroundScheduler(timezone=Config().get_timezone(), executors={'default': ThreadPoolExecutor(30)})
        self._scheduler = scheduler
        self._refresh_schedules(scheduler)
        scheduler.add_job(self._refresh_schedules, 'interval', seconds=30, args=[scheduler], id='reload')
        scheduler.start()

    def _refresh_schedules(self, scheduler):
        tasks = rss_management("schedules")
        active = set()
        for task in tasks:
            interval = str(task.get("interval") or "").strip()
            job_id = f'rss:{task["id"]}'
            active.add(job_id)
            args = [task["id"], interval]
            current = scheduler.get_job(job_id)
            if current and list(current.args) == args:
                continue
            try:
                if interval.isdigit() and int(interval) > 0:
                    scheduler.add_job(self.check_task_rss, 'interval', minutes=int(interval), args=args,
                                      id=job_id, replace_existing=True)
                else:
                    trigger = CronTrigger.from_crontab(interval, timezone=scheduler.timezone)
                    scheduler.add_job(self.check_task_rss, trigger, args=args, id=job_id, replace_existing=True)
            except (ValueError, OverflowError):
                active.discard(job_id)
                log.warn(f'【RssChecker】订阅任务 {task["id"]} 的执行周期无效')
        for job in scheduler.get_jobs():
            if job.id.startswith('rss:') and job.id not in active:
                scheduler.remove_job(job.id)

    @staticmethod
    def get_rsstask_info(taskid=None):
        reply = rss_management("get_userrss_task", {"id": taskid})
        if reply["code"]:
            raise RuntimeError("无法读取自定义订阅")
        return reply["detail"]

    @resource_filter_batch()
    def check_task_rss(self, taskid, scheduled_interval=None):
        """
        处理自定义RSS任务，由定时服务调用
        :param taskid: 自定义RSS的ID
        """
        if not taskid:
            return
        # 需要下载的项目
        rss_download_torrents = []
        # 需要订阅的项目
        rss_subscribe_torrents = []
        # 任务信息
        taskinfo = self.get_rsstask_info(taskid)
        if not taskinfo:
            return
        if scheduled_interval is not None and (not taskinfo["state"] or str(taskinfo["interval"]).strip() != scheduled_interval):
            return
        rss_result = self.__parse_userrss_result(taskinfo)
        if len(rss_result) == 0:
            log.warn("【RssChecker】%s 未下载到数据" % taskinfo.get("name"))
            return
        else:
            log.info("【RssChecker】%s 获取数据：%s" % (taskinfo.get("name"), len(rss_result)))
        # 处理RSS结果
        res_num = 0
        no_exists = {}
        seen_subscriptions = set()
        if taskinfo["uses"] == "D":
            states = _rss_download_status(taskid, rss_result)
            processed = [state != "new" for state in states]
            if "pending" in states:
                log.warn(f"【RssChecker】{taskinfo.get('name')} 有下载待核对")
            taskinfo.update(_rss_history("progress", id=int(taskid)))
        else:
            processed = _rss_processed(taskinfo["uses"], rss_result)
        for res, already_processed in zip(rss_result, processed, strict=True):
            try:
                # 种子名
                title = res.get('title')
                if not title:
                    continue
                # 种子链接
                enclosure = res.get('enclosure')
                # 种子页面
                page_url = res.get('link')
                # 种子大小
                size = StringUtils.str_filesize(res.get('size'))
                # 年份
                year = str(res.get("year") or "")[:4]
                # 类型
                mediatype = res.get('type')
                if mediatype:
                    mediatype = MediaType.MOVIE if mediatype == "movie" else MediaType.TV

                log.info("【RssChecker】开始处理：%s" % title)

                task_type = taskinfo.get("uses")
                meta_name = "%s %s" % (title, year) if year else title
                # 检查是否已处理过
                if already_processed or (task_type == "R" and meta_name in seen_subscriptions):
                    log.info("【RssChecker】%s 已处理过" % title)
                    continue

                if task_type == "D":
                    # 识别种子名称，开始搜索TMDB
                    media_info = MetaInfo(title=meta_name,
                                          mtype=mediatype)
                    cache_info = self.media.get_cache_info(media_info)
                    if taskinfo.get("recognization") == "Y":
                        if cache_info.get("id"):
                            # 有缓存，直接使用缓存
                            media_info.tmdb_id = cache_info.get("id")
                            media_info.type = cache_info.get("type")
                            media_info.title = cache_info.get("title")
                            media_info.year = cache_info.get("year")
                        else:
                            media_info = self.media.get_media_info(title=meta_name,
                                                                   mtype=mediatype)
                            if not media_info:
                                log.warn("【RssChecker】%s 识别媒体信息出错！" % title)
                                continue
                            if not media_info.tmdb_info:
                                log.info("【RssChecker】%s 识别为 %s 未匹配到媒体信息" % (title, media_info.get_name()))
                                continue
                        # 检查是否已存在
                        if media_info.type == MediaType.MOVIE:
                            exist_flag, no_exists, _ = self.downloader.check_exists_medias(meta_info=media_info,
                                                                                           no_exists=no_exists)
                            if exist_flag is None:
                                continue
                            if exist_flag:
                                log.info("【RssChecker】电影 %s 已存在" % media_info.get_title_string())
                                continue
                        else:
                            exist_flag, no_exists, _ = self.downloader.check_exists_medias(meta_info=media_info,
                                                                                           no_exists=no_exists)
                            # 当前剧集已存在，跳过
                            if exist_flag is None:
                                continue
                            if exist_flag:
                                # 已全部存在
                                if not no_exists or not no_exists.get(
                                        media_info.tmdb_id):
                                    log.info("【RssChecker】电视剧 %s %s 已存在" % (
                                        media_info.get_title_string(), media_info.get_season_episode_string()))
                                continue
                            if no_exists.get(media_info.tmdb_id):
                                log.info("【RssChecker】%s 缺失季集：%s"
                                         % (media_info.get_title_string(), no_exists.get(media_info.tmdb_id)))
                    # 大小及种子页面
                    media_info.set_torrent_info(size=size,
                                                page_url=page_url,
                                                site=taskinfo.get("name"),
                                                enclosure=enclosure)
                    # 检查种子是否匹配过滤条件
                    filter_args = {
                        "include": taskinfo.get("include"),
                        "exclude": taskinfo.get("exclude"),
                        "rule": taskinfo.get("filter")
                    }
                    match_flag, res_order, match_msg = self.filter.check_torrent_filter(meta_info=media_info,
                                                                                        filter_args=filter_args)
                    # 未匹配
                    if not match_flag:
                        log.info(f"【RssChecker】{match_msg}")
                        continue
                    else:
                        # 匹配优先级
                        media_info.set_torrent_info(res_order=res_order)
                        if taskinfo.get("recognization") == "Y":
                            log.info("【RssChecker】%s 识别为 %s %s 匹配成功" % (
                                title,
                                media_info.get_title_string(),
                                media_info.get_season_episode_string()))
                            # 补充TMDB完整信息
                            if not media_info.tmdb_info:
                                media_info.set_tmdb_info(self.media.get_tmdb_info(mtype=media_info.type,
                                                                                  tmdbid=media_info.tmdb_id))
                        else:
                            log.info(f"【RssChecker】{title}  匹配成功")
                    # 添加下载列表
                    if not enclosure:
                        log.warn("【RssChecker】%s RSS报文中没有enclosure种子链接" % taskinfo.get("name"))
                        continue
                    if media_info not in rss_download_torrents:
                        rss_download_torrents.append(media_info)
                        res_num = res_num + 1
                elif task_type == "R":
                    # 识别种子名称，开始搜索TMDB
                    media_info = MetaInfo(title=meta_name, mtype=mediatype)
                    # 检查种子是否匹配过滤条件
                    filter_args = {
                        "include": taskinfo.get("include"),
                        "exclude": taskinfo.get("exclude"),
                        "rule": -1
                    }
                    match_flag, _, match_msg = self.filter.check_torrent_filter(meta_info=media_info,
                                                                                filter_args=filter_args)
                    # 未匹配
                    if not match_flag:
                        log.info(f"【RssChecker】{match_msg}")
                        continue
                    # 检查是否已订阅过
                    if self.dbhelper.check_rss_history(type_str="MOV" if media_info.type == MediaType.MOVIE else "TV",
                                                       name=media_info.title,
                                                       year=media_info.year,
                                                       season=media_info.get_season_string()):
                        log.info(
                            f"【RssChecker】{media_info.get_title_string()}{media_info.get_season_string()} 已订阅过")
                        continue
                    # 订阅meta_name存enclosure与下载区别
                    media_info.set_torrent_info(enclosure=meta_name)
                    # 添加处理历史
                    self.rsshelper.insert_rss_torrents(media_info)
                    seen_subscriptions.add(meta_name)
                    if media_info not in rss_subscribe_torrents:
                        rss_subscribe_torrents.append(media_info)
                        res_num = res_num + 1
                else:
                    continue
            except Exception as e:
                ExceptionUtils.exception_traceback(e)
                log.error("【RssChecker】处理RSS发生错误：%s - %s" % (str(e), traceback.format_exc()))
                continue
        log.info("【RssChecker】%s 处理结束，匹配到 %s 个有效资源" % (taskinfo.get("name"), res_num))
        # 添加下载
        for media in rss_download_torrents:
            self._download_article(taskinfo, media, scheduled=True)
        if rss_download_torrents:
            taskinfo.update(_rss_history("progress", id=int(taskid)))
        # 添加订阅
        if rss_subscribe_torrents:
            for media in rss_subscribe_torrents:
                code, msg, rss_media = self.subscribe.add_rss_subscribe(
                    mtype=media.type,
                    name=media.get_name(),
                    year=media.year,
                    channel=RssType.Manual,
                    season=media.begin_season,
                    rss_sites=taskinfo.get("sites", {}).get("rss_sites"),
                    search_sites=taskinfo.get("sites", {}).get("search_sites"),
                    over_edition=True if taskinfo.get("over_edition") else False,
                    filter_restype=taskinfo.get("filter_args", {}).get("restype"),
                    filter_pix=taskinfo.get("filter_args", {}).get("pix"),
                    filter_team=taskinfo.get("filter_args", {}).get("team"),
                    filter_rule=taskinfo.get("filter"),
                    save_path=taskinfo.get("save_path"),
                    download_setting=taskinfo.get("download_setting"),
                    in_from=SearchType.USERRSS
                )
                if not rss_media or code != 0:
                    log.warn("【RssChecker】%s 添加订阅失败：%s" % (media.get_name(), msg))

        # 更新状态
        counter = len(rss_subscribe_torrents)
        if counter:
            _rss_history("increment", id=int(taskid), count=counter)

    def __parse_userrss_result(self, taskinfo):
        """
        获取RSS链接数据，根据PARSER进行解析获取返回结果
        """
        task_name = taskinfo.get("name")
        rss_urls = taskinfo.get("address")
        rss_parsers = taskinfo.get("parser")
        count = min(len(rss_urls), len(rss_parsers))
        rss_result = []
        for i in range(count):
            rss_url = rss_urls[i]
            if not rss_url:
                continue
            # 检查解析器有效性
            rss_parser = self.get_userrss_parser(rss_parsers[i])
            if not rss_parser:
                log.error(f"【RssChecker】任务 {task_name} RSS地址 {rss_url} 配置解析器不存在")
                continue
            parser_name = rss_parser.get("name")
            if not rss_parser.get("format"):
                log.error(f"【RssChecker】任务 {task_name} 配置解析器 {parser_name} 格式不正确")
                continue
            try:
                rss_parser_format = json.loads(rss_parser.get("format"))
            except Exception as e:
                ExceptionUtils.exception_traceback(e)
                log.error(f"【RssChecker】任务 {task_name} 配置解析器 {parser_name} 不是合法的Json格式")
                continue

            # 拼装链接
            if rss_parser.get("params"):
                _dict = {
                    "TMDBKEY": Config().get_config("app").get("rmt_tmdbkey")
                }
                try:
                    param_url = rss_parser.get("params").format(**_dict)
                except Exception as e:
                    ExceptionUtils.exception_traceback(e)
                    log.error(f"【RssChecker】任务 {task_name} 配置解析器 {parser_name} 附加参数不合法")
                    continue
                rss_url = "%s?%s" % (rss_url, param_url) if rss_url.find("?") == -1 else "%s&%s" % (rss_url, param_url)
            # 请求数据
            try:
                ret = RequestUtils(proxies=Config().get_proxies() if taskinfo.get("proxy") else None
                                   ).get_res(rss_url)
                if not ret:
                    continue
                ret.encoding = ret.apparent_encoding
            except Exception as e2:
                ExceptionUtils.exception_traceback(e2)
                continue
            # 解析数据 XPATH
            if rss_parser.get("type") == "XML":
                try:
                    result_tree = etree.XML(ret.text.encode("utf-8"))
                    item_list = result_tree.xpath(rss_parser_format.get("list")) or []
                    for item in item_list:
                        rss_item = {}
                        for key, attr in rss_parser_format.get("item", {}).items():
                            if attr.get("path"):
                                if attr.get("namespaces"):
                                    value = item.xpath("//ns:%s" % attr.get("path"),
                                                       namespaces={"ns": attr.get("namespaces")})
                                else:
                                    value = item.xpath(attr.get("path"))
                            elif attr.get("value"):
                                value = attr.get("value")
                            else:
                                continue
                            if value:
                                rss_item.update({key: value[0]})
                        rss_item.update({"address_index": i+1})
                        rss_result.append(rss_item)
                except Exception as err:
                    ExceptionUtils.exception_traceback(err)
                    log.error(f"【RssChecker】任务 {task_name} RSS地址 {rss_url} 获取的订阅报文无法解析：{str(err)}")
                    continue
            elif rss_parser.get("type") == "JSON":
                try:
                    result_json = json.loads(ret.text)
                except Exception as err:
                    ExceptionUtils.exception_traceback(err)
                    log.error(f"【RssChecker】任务 {task_name} RSS地址 {rss_url} 获取的订阅报文不是合法的Json格式：{str(err)}")
                    continue
                item_list = jsonpath.jsonpath(result_json, rss_parser_format.get("list"))[0]
                if not isinstance(item_list, list):
                    log.error(f"【RssChecker】任务 {task_name} RSS地址 {rss_url} 获取的订阅报文list后不是列表")
                    continue
                for item in item_list:
                    rss_item = {}
                    for key, attr in rss_parser_format.get("item", {}).items():
                        if attr.get("path"):
                            value = jsonpath.jsonpath(item, attr.get("path"))
                        elif attr.get("value"):
                            value = attr.get("value")
                        else:
                            continue
                        if value:
                            rss_item.update({key: value[0]})
                    rss_item.update({"address_index": i+1})
                    rss_result.append(rss_item)
        return rss_result

    @staticmethod
    def get_userrss_parser(pid=None):
        reply = rss_management("get_rssparser", {"id": pid})
        if reply["code"]:
            raise RuntimeError("无法读取 RSS 解析器")
        return reply["detail"]

    def get_rss_articles(self, taskid):
        """
        查看自定义RSS报文
        :param taskid: 自定义RSS的ID
        """
        if not taskid:
            return
        # 下载订阅的文章列表
        rss_articles = []
        # 任务信息
        taskinfo = self.get_rsstask_info(taskid)
        if not taskinfo:
            return
        rss_result = self.__parse_userrss_result(taskinfo)
        if len(rss_result) == 0:
            return []
        processed = _rss_processed(taskinfo["uses"], rss_result)
        for res, already_processed in zip(rss_result, processed, strict=True):
            try:
                # 种子名
                title = res.get('title')
                if not title:
                    continue
                # 种子链接
                enclosure = res.get('enclosure')
                # 种子页面
                link = res.get('link')
                # 副标题
                description = res.get('description')
                # 种子大小
                size = StringUtils.str_filesize(res.get('size'))
                # 发布日期
                date = StringUtils.unify_datetime_str(res.get('date')) or ""
                # 年份
                year = str(res.get("year") or "")[:4]
                # 检查是不是处理过
                finish_flag = already_processed
                # 信息聚合
                params = {
                    "title": title,
                    "link": link,
                    "enclosure": enclosure,
                    "size": size,
                    "description": description,
                    "date": date,
                    "finish_flag": finish_flag,
                    "year": year,
                    "address_index": res.get("address_index")
                }
                if params not in rss_articles:
                    rss_articles.append(params)
            except Exception as e:
                ExceptionUtils.exception_traceback(e)
                log.error("【RssChecker】获取RSS报文发生错误：%s - %s" % (str(e), traceback.format_exc()))
        return sorted(rss_articles, key=lambda x: x['date'], reverse=True)

    def test_rss_articles(self, taskid, title):
        """
        测试RSS报文
        :param taskid: 自定义RSS的ID
        :param title: RSS报文title
        """
        # 任务信息
        taskinfo = self.get_rsstask_info(taskid)
        if not taskinfo:
            return
        # 识别种子名称，开始搜索TMDB
        media_info = MetaInfo(title=title)
        cache_info = self.media.get_cache_info(media_info)
        if cache_info.get("id"):
            # 有缓存，直接使用缓存
            media_info.tmdb_id = cache_info.get("id")
            media_info.type = cache_info.get("type")
            media_info.title = cache_info.get("title")
            media_info.year = cache_info.get("year")
        else:
            media_info = self.media.get_media_info(title=title)
            if not media_info:
                log.warn("【RssChecker】%s 识别媒体信息出错！" % title)
        # 检查是否匹配
        filter_args = {
            "include": taskinfo.get("include"),
            "exclude": taskinfo.get("exclude"),
            "rule": taskinfo.get("filter") if taskinfo.get("uses") == "D" else None
        }
        match_flag, res_order, match_msg = self.filter.check_torrent_filter(meta_info=media_info,
                                                                            filter_args=filter_args)
        # 未匹配
        if not match_flag:
            log.info(f"【RssChecker】{match_msg}")
        else:
            log.info("【RssChecker】%s 识别为 %s %s 匹配成功" % (
                title,
                media_info.get_title_string(),
                media_info.get_season_episode_string()))
        media_info.set_torrent_info(res_order=res_order)
        # 检查是否已存在
        no_exists = {}
        exist_flag = False
        if not media_info.tmdb_id:
            log.info("【RssChecker】%s 识别为 %s 未匹配到媒体信息" % (title, media_info.get_name()))
        else:
            if media_info.type == MediaType.MOVIE:
                exist_flag, no_exists, _ = self.downloader.check_exists_medias(meta_info=media_info,
                                                                               no_exists=no_exists)
                if exist_flag:
                    log.info("【RssChecker】电影 %s 已存在" % media_info.get_title_string())
            else:
                exist_flag, no_exists, _ = self.downloader.check_exists_medias(meta_info=media_info,
                                                                               no_exists=no_exists)
                if exist_flag:
                    # 已全部存在
                    if not no_exists or not no_exists.get(
                            media_info.tmdb_id):
                        log.info("【RssChecker】电视剧 %s %s 已存在" % (
                            media_info.get_title_string(), media_info.get_season_episode_string()))
                if no_exists.get(media_info.tmdb_id):
                    log.info("【RssChecker】%s 缺失季集：%s"
                             % (media_info.get_title_string(), no_exists.get(media_info.tmdb_id)))
        return media_info, match_flag, exist_flag

    def download_rss_articles(self, taskid, articles):
        """
        RSS报文下载
        :param taskid: 自定义RSS的ID
        :param articles: 报文(title/enclosure)
        """
        if not taskid:
            return
        # 任务信息
        taskinfo = self.get_rsstask_info(taskid)
        if not taskinfo:
            return
        states = _rss_download_status(taskid, articles)
        for article, state in zip(articles, states, strict=True):
            if state == "pending":
                return False
            if state == "processed":
                continue
            media = self.media.get_media_info(title=article.get("title"))
            media.set_torrent_info(enclosure=article.get("enclosure"))
            if not self._download_article(taskinfo, media, scheduled=False):
                return False
        return True

    def _download_article(self, task, media, scheduled):
        article = {"taskId": int(task["id"]), "torrent": media.org_string, "enclosure": media.enclosure,
                   "title": media.title, "year": str(media.year) if media.year is not None else None,
                   "type": media.type.value, "season": media.get_season_string(),
                   "episode": media.get_episode_string(), "scheduled": scheduled}
        if scheduled and task.get("recognization") == "Y" and media.type != MediaType.MOVIE:
            article["tv"] = {"id": str(media.tmdb_id), "season": int(media.get_season_seq()), "name": media.title}
        _, receipt, _, message = self.downloader.download(
            media_info=media, download_dir=task.get("save_path"), download_setting=task.get("download_setting"),
            in_from=SearchType.USERRSS, proxy=task.get("proxy"), rss_article=article)
        if receipt or article.get("processed"):
            return True
        log.error(f"【RssChecker】{media.get_title_string()} 添加下载失败：{message}")
        return False

    def stop_service(self):
        """
        停止服务
        """
        try:
            if self._scheduler:
                self._scheduler.remove_all_jobs()
                if self._scheduler.running:
                    self._scheduler.shutdown()
                self._scheduler = None
        except Exception as e:
            print(str(e))

    def is_article_processed(self, task_type, title, year, enclosure):
        """
        检查报文是否已处理
        :param task_type: 订阅任务类型
        :param title: 报文标题
        :param year: 报文年份
        :param enclosure: 报文链接
        :return:
        """
        article = {"title": title, "year": year, "enclosure": enclosure}
        return _rss_processed(task_type, [article])[0]
