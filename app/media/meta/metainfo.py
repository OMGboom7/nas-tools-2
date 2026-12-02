import os.path
import regex as re

import log
from app.helper import WordsHelper
from app.media.meta.metaanime import MetaAnime
from app.media.meta.metavideo import MetaVideo
from app.media.meta.metavideov2 import MetaVideoV2
from app.utils.types import MediaType
from config import Config, RMT_MEDIAEXT
from app.helper import FfmpegHelper

def MetaInfo(title,
             subtitle=None,
             mtype=None,
             filePath=None,
             media_type=None,
             cn_name=None,
             en_name=None,
             tmdb_id=None,
             imdb_id=None):
    """
    媒体整理入口，根据名称和副标题，判断是哪种类型的识别，返回对应对象
    :param title: 标题、种子名、文件名
    :param subtitle: 副标题、描述
    :param mtype: 指定识别类型，为空则自动识别类型
    :return: MetaAnime、MetaVideo
    """

    # 使用ffmpeg获取视频元数据状态
    media = Config().get_config('media')
    ffmpeg_video_meta_enable = False
    if media:
        ffmpeg_video_meta_enable = media.get('ffmpeg_video_meta', False) or False
    # 记录原始名称
    org_title = title
    # 应用自定义识别词，获取识别词处理后名称
    rev_title, msg, used_info = WordsHelper().process(title)
    if rev_title and ffmpeg_video_meta_enable and filePath:
        rev_title = FfmpegHelper.complete_video_title(rev_title, filePath)
    if subtitle:
        subtitle, _, _ = WordsHelper().process(subtitle)

    if msg:
        for msg_item in msg:
            log.warn("【Meta】%s" % msg_item)

    # 判断是否处理文件
    if org_title and os.path.splitext(org_title)[-1] in RMT_MEDIAEXT:
        fileflag = True
    else:
        fileflag = False

    laboratory = Config().get_config('laboratory')
    recognize_enhance_enable = False
    if laboratory:
        recognize_enhance_enable = laboratory.get('recognize_enhance_enable', False) or False

    if recognize_enhance_enable:
         meta_info = MetaVideoV2(rev_title, subtitle, fileflag, filePath, media_type, cn_name, en_name, tmdb_id, imdb_id)
    else:
        if mtype == MediaType.ANIME or is_anime(rev_title):
            meta_info = MetaAnime(rev_title, subtitle, fileflag, filePath, media_type, cn_name, en_name, tmdb_id, imdb_id)
        else:
            meta_info = MetaVideo(rev_title, subtitle, fileflag, filePath, media_type, cn_name, en_name, tmdb_id, imdb_id)
    # 设置原始名称
    meta_info.org_string = org_title
    # 设置识别词处理后名称
    meta_info.rev_string = rev_title
    # 设置应用的识别词
    meta_info.ignored_words = used_info.get("ignored")
    meta_info.replaced_words = used_info.get("replaced")
    meta_info.offset_words = used_info.get("offset")

    return meta_info


def is_anime(name):
    """
    判断是否为动漫
    :param name: 名称
    :return: 是否动漫
    """
    if not name:
        return False
    if re.search(r'【[+0-9XVPI-]+】\s*【', name, re.IGNORECASE):
        return True
    if re.search(r'\s+-\s+[\dv]{1,4}\s+', name, re.IGNORECASE):
        return True
    if re.search(r"S\d{2}\s*-\s*S\d{2}|S\d{2}|\s+S\d{1,2}|EP?\d{2,4}\s*-\s*EP?\d{2,4}|EP?\d{2,4}|\s+EP?\d{1,4}", name,
                 re.IGNORECASE):
        return False
    if re.search(r'\[[+0-9XVPI-]+]\s*\[', name, re.IGNORECASE):
        return True
    return False
