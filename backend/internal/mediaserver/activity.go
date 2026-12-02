package mediaserver

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Activity struct {
	Type  string `json:"type"`
	Event string `json:"event"`
	Date  string `json:"date"`
}

const activityTimeLayout = "2006-01-02 15:04:05"

var activityZone = time.FixedZone("UTC+8", 8*3600)

func (client *Client) Activity(ctx context.Context, limit int) ([]Activity, error) {
	if limit < 1 || limit > 30 {
		return nil, ErrConfiguration
	}
	if client.kind == "plex" {
		return client.plexActivity(ctx, limit)
	}
	endpoint := *client.endpoint
	endpoint.Path = strings.TrimSuffix(endpoint.Path, "/System/Info") + "/System/ActivityLog/Entries"
	login := "AuthenticationSucceeded"
	if client.kind == "jellyfin" {
		login = "SessionStarted"
		endpoint.RawQuery = url.Values{"Limit": {strconv.Itoa(limit)}}.Encode()
	}
	var response struct {
		Items []struct{ Type, Name, ShortOverview, Date string }
	}
	if err := client.readJSON(ctx, endpoint.String(), &response); err != nil {
		return nil, err
	}
	if response.Items == nil {
		return nil, ErrResponse
	}
	result := []Activity{}
	for _, item := range response.Items {
		entry := Activity{Event: item.Name, Date: item.Date}
		switch item.Type {
		case login:
			entry.Type = "LG"
			if item.ShortOverview != "" {
				entry.Event += ", " + item.ShortOverview
			}
		case "VideoPlayback", "VideoPlaybackStopped":
			entry.Type = "PL"
		default:
			continue
		}
		if date, err := time.Parse(time.RFC3339Nano, item.Date); err == nil {
			entry.Date = date.In(activityZone).Format(activityTimeLayout)
		}
		result = append(result, entry)
		if len(result) == limit {
			break
		}
	}
	return result, nil
}

type plexActivityItem struct {
	Type    string      `xml:"type,attr" json:"type"`
	Title   string      `xml:"title,attr" json:"title"`
	Series  string      `xml:"grandparentTitle,attr" json:"grandparentTitle"`
	Season  json.Number `xml:"parentIndex,attr" json:"parentIndex"`
	Episode json.Number `xml:"index,attr" json:"index"`
	Year    json.Number `xml:"year,attr" json:"year"`
	Viewed  json.Number `xml:"lastViewedAt,attr" json:"lastViewedAt"`
}

func (client *Client) plexActivity(ctx context.Context, limit int) ([]Activity, error) {
	q := url.Values{"type": {"1,4"}, "sort": {"lastViewedAt:desc"}, "limit": {strconv.Itoa(limit)}, "X-Plex-Container-Start": {"0"}, "X-Plex-Container-Size": {strconv.Itoa(limit)}}
	raw, err := client.plexGET(ctx, "/library/all", q)
	if err != nil {
		return nil, err
	}
	var rows []plexActivityItem
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("<")) {
		var reply struct {
			XMLName xml.Name           `xml:"MediaContainer"`
			Videos  []plexActivityItem `xml:"Video"`
		}
		if xml.Unmarshal(raw, &reply) != nil {
			return nil, ErrResponse
		}
		rows = reply.Videos
	} else {
		var reply struct {
			Container *struct {
				Metadata []plexActivityItem
				Size     *int
			} `json:"MediaContainer"`
		}
		if json.Unmarshal(raw, &reply) != nil || reply.Container == nil || reply.Container.Metadata == nil && (reply.Container.Size == nil || *reply.Container.Size != 0) {
			return nil, ErrResponse
		}
		rows = reply.Container.Metadata
	}
	type viewed struct {
		stamp    int64
		activity Activity
	}
	history := []viewed{}
	for _, row := range rows {
		stamp, e := row.Viewed.Int64()
		if e != nil || stamp <= 0 {
			continue
		}
		event := ""
		switch row.Type {
		case "movie":
			event = "开始播放电影 " + row.Title
			if row.Year != "" {
				event += " (" + row.Year.String() + ")"
			}
		case "episode":
			event = fmt.Sprintf("开始播放剧集 %s S%sE%s %s", row.Series, row.Season, row.Episode, row.Title)
		default:
			continue
		}
		history = append(history, viewed{stamp, Activity{"PL", event, time.Unix(stamp, 0).Local().Format(activityTimeLayout)}})
	}
	sort.SliceStable(history, func(i, j int) bool { return history[i].stamp > history[j].stamp })
	n := min(limit, len(history))
	result := make([]Activity, 0, n)
	for _, v := range history[:n] {
		result = append(result, v.activity)
	}
	return result, nil
}
