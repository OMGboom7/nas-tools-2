import json

from app.utils.types import MediaType
from config import run_go_helper


def _request(operation, **fields):
    payload = json.dumps(fields, ensure_ascii=False).encode("utf-8")
    return json.loads(run_go_helper("recognition-cache", operation, payload=payload, timeout=120))


def manage_recognition_cache(action, data=None):
    return _request(action, **(data or {}))


class MetaHelper:
    """Compatibility interface for callers that still use Python media objects."""

    def clear_meta_data(self):
        _request("clear")

    def get_meta_data_by_key(self, key):
        entry = _request("get", key=key) if key else None
        return self._typed_entry(entry)

    @staticmethod
    def _typed_entry(entry):
        if not entry:
            return {}
        if entry.get("type") in MediaType._value2member_map_:
            entry["type"] = MediaType(entry["type"])
        return entry

    def resolve_file_identity(self, media, parent, grandparent):
        def fields(item):
            if item is None:
                return None
            return {"cn_name": item.cn_name, "en_name": item.en_name, "year": item.year,
                    "begin_season": item.begin_season, "type": item.type.value if item.type else ""}

        result = _request("file-identity", file=fields(media), parent=fields(parent), grandparent=fields(grandparent))
        merged = result["file"]
        for key in ("cn_name", "en_name"):
            if merged[key] or getattr(media, key):
                setattr(media, key, merged[key])
        media.year, media.begin_season = merged["year"], merged["begin_season"]
        if merged["type"]:
            media.type = MediaType(merged["type"])
        return result["key"], self._typed_entry(result["cache"])

    def dump_meta_data(self, search, page, num):
        result = _request("list", search=search or "", page=page, size=num)
        items = []
        for row in result["items"]:
            key, entry = row["key"], row["entry"]
            info = {field: entry.get(field) for field in ("id", "title", "year", "poster_path", "backdrop_path")}
            info["media_type"] = entry.get("type")
            display = key.replace("[电影]", "").replace("[电视剧]", "").replace("[未知]", "").replace("-None", "")
            items.append((key, info, display))
        return result["total"], items

    def delete_meta_data(self, key):
        return _request("delete", key=key) if key else None

    def delete_meta_data_by_tmdbid(self, tmdbid):
        if tmdbid is not None:
            _request("delete-id", id=str(tmdbid))

    def delete_unknown_meta(self):
        _request("clear-unknown")

    def modify_meta_data(self, key, title):
        return _request("rename", key=key, title=title) if key else None

    def update_meta_data(self, meta_data):
        if meta_data:
            entries = {key: dict(entry) for key, entry in meta_data.items()}
            for entry in entries.values():
                if isinstance(entry.get("type"), MediaType):
                    entry["type"] = entry["type"].value
            _request("put", entries=entries)

    def get_cache_title(self, key):
        entry = self.get_meta_data_by_key(key)
        return entry.get("title") if entry.get("id") else None

    def set_cache_title(self, key, cn_title):
        self.modify_meta_data(key, cn_title)
