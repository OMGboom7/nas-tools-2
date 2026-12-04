import json
import subprocess
from contextlib import ExitStack, contextmanager
from threading import local

from app.media.meta import ReleaseGroupsMatcher
from app.utils import StringUtils
from app.utils.commons import singleton
from app.utils.types import MediaType
from config import go_helper_path, run_go_helper


class ResourceFilterUnavailable(RuntimeError):
    pass


_sessions = local()


@contextmanager
def resource_filter_batch():
    if hasattr(_sessions, "stack"):
        yield
        return
    with ExitStack() as stack:
        _sessions.stack = stack
        _sessions.process = None
        try:
            yield
        finally:
            del _sessions.stack, _sessions.process


def _filter_call(op, **query):
    try:
        frame = json.dumps(dict(query, op=op), ensure_ascii=False, allow_nan=False).encode() + b"\n"
        if len(frame) > 512 * 1024:
            raise ResourceFilterUnavailable("资源筛选数据超过单条限制")
        if not hasattr(_sessions, "stack"):
            reply = run_go_helper("filter-resources", payload=frame)
        else:
            process = _sessions.process
            if process is None:
                process = _sessions.stack.enter_context(subprocess.Popen(
                    [go_helper_path(), "filter-resources"], stdin=subprocess.PIPE,
                    stdout=subprocess.PIPE, stderr=subprocess.DEVNULL))
                _sessions.process = process
            process.stdin.write(frame)
            process.stdin.flush()
            reply = process.stdout.readline()
        result = json.loads(reply)
        if isinstance(result, dict) and result.get("error"):
            raise ResourceFilterUnavailable("资源筛选暂不可用，请检查过滤规则后重试")
        return result
    except (OSError, ValueError, TypeError, subprocess.SubprocessError) as err:
        raise ResourceFilterUnavailable("资源筛选暂不可用，请检查过滤规则后重试") from err


class LocalTitleMatcher:
    def __init__(self, media, catalog):
        info = media.tmdb_info or {}
        movie = media.type == MediaType.MOVIE
        movie_details = info.get("media_type") == MediaType.MOVIE
        alternatives = info.get("alternative_titles") or {}
        self.target = {
            "movie": movie, "id": str(info.get("id") or ""), "original": media.original_title,
            "input": media.org_string, "year": str(media.year or ""),
            "catalogName": info.get("title" if movie_details else "name"),
            "aliases": [{"country": item.get("iso_3166_1"), "title": item.get("title")}
                        for item in alternatives.get("titles" if movie_details else "results") or []],
            "seasons": info.get("number_of_seasons") or 0,
            "airDates": [s.get("air_date") or "" for s in info.get("seasons") or []],
        }
        self.catalog = catalog
        self.kind = media.type
        self.choices = None

    def matches(self, meta, release, description):
        query = {"target": self.target, "name": meta.get_name(), "release": release, "description": description,
                 "year": str(meta.year or ""), "season": meta.begin_season, "endSeason": meta.end_season,
                 "choices": self.choices}
        decision = _filter_call("localTitle", localTitle=query)
        if decision.get("lookup"):
            candidates = self.catalog.get_tmdb_infos(title=decision["lookup"], mtype=self.kind, page=1)
            self.choices = [{"id": str(c.get("id") or ""), "title": c.get("title"),
                             "originalName": c.get("original_name"), "name": c.get("name")}
                            for c in candidates or []]
            query["choices"] = self.choices
            decision = _filter_call("localTitle", localTitle=query)
        return decision["match"]


def _group_id(value):
    try:
        return int(value or 0)
    except (TypeError, ValueError) as err:
        raise ResourceFilterUnavailable("过滤规则组编号有误") from err


def _factor(value):
    return float(value) if value is not None and value != "" else None


def filter_page(command, data=None):
    payload = json.dumps(data or {}, ensure_ascii=False).encode()
    try:
        return json.loads(run_go_helper("filter-page", command, payload=payload))
    except (OSError, ValueError, subprocess.SubprocessError) as err:
        if command == "groups":
            raise ResourceFilterUnavailable("过滤规则组读取失败") from err
        return {"code": -1, "msg": "过滤规则服务暂不可用"}


@singleton
class Filter:
    def __init__(self):
        self.init_config()

    def init_config(self):
        self.rg_matcher = ReleaseGroupsMatcher()

    def get_rule_groups(self, groupid=None, default=False):
        groups = [{"id": group["ID"], "name": group["Name"], "note": group["Note"],
                   "default": "Y" if group["Default"] else "N"} for group in filter_page("groups")]
        if groupid or default:
            return next((group for group in groups if str(groupid) == str(group["id"])
                         or (default and group["default"] == "Y")), {})
        return groups

    def get_rule_first_order(self, rulegroup):
        return _filter_call("highest", group=_group_id(rulegroup))

    def is_rule_free(self, rulegroup=None):
        return _filter_call("needsPromotion", group=_group_id(rulegroup))

    @staticmethod
    def is_torrent_match_sey(media_info, s_num, e_num, year_str):
        def numbers(value):
            if value is None or value == "":
                return []
            return [int(item) for item in (value if isinstance(value, (list, tuple)) else [value])]
        return _filter_call("scope", scope={
            "wantedSeasons": numbers(s_num), "wantedEpisodes": numbers(e_num),
            "seasons": numbers(media_info.get_season_list()) if s_num is not None else [],
            "episodes": numbers(media_info.get_episode_list()) if e_num is not None else [],
            "wantedYear": str(year_str or ""), "year": str(media_info.year or ""),
        })

    def _match(self, media, args, upload=None, download=None, require_known=True):
        size = StringUtils.num_filesize(media.size)
        decision = _filter_call("match", filter={
            "group": _group_id(args.get("rule")), "original": media.org_string,
            "metadata": {"title": media.rev_string, "subtitle": media.subtitle,
                         "movie": media.type == MediaType.MOVIE, "episodes": int(media.total_episodes or 0),
                         "sizeBytes": size, "uploadFactor": _factor(media.upload_volume_factor),
                         "downloadFactor": _factor(media.download_volume_factor), "requireKnown": require_known},
            "quality": args.get("restype"), "edition": media.get_edtion_string() if args.get("restype") else "",
            "resolution": args.get("pix"), "pixels": media.resource_pix,
            "team": args.get("team"), "releaseGroup": media.resource_team,
            "separator": self.rg_matcher.custom_separator,
            "include": args.get("include"), "exclude": args.get("exclude"), "keyword": args.get("key"),
            "promotion": args.get("sp_state"), "upload": _factor(upload), "download": _factor(download),
        })
        if decision["SizeChecked"]:
            media.size = size
        if decision["Team"]:
            media.resource_team = decision["Team"]
        return decision

    def check_rules(self, meta_info, rulegroup=None):
        if not meta_info:
            return False, 0, ""
        result = self._match(meta_info, {"rule": rulegroup}, require_known=False)
        return result["Matched"], result["Order"], result["GroupName"]

    def check_torrent_filter(self, meta_info, filter_args, uploadvolumefactor=None, downloadvolumefactor=None):
        result = self._match(meta_info, filter_args, uploadvolumefactor, downloadvolumefactor)
        reason = result["Reason"]
        if not reason:
            source = "订阅/站点" if filter_args.get("rule") else "默认"
            reason = (f"{meta_info.org_string} 大小：{StringUtils.str_filesize(meta_info.size)} "
                      f"促销：{meta_info.get_volume_factor_string()} 不符合{source}过滤规则 {result['GroupName']} 要求")
        return result["Matched"], result["Order"], reason
