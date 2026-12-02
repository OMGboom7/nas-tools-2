package pan115

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Keep the original fields for classic callers. The React task list uses the
// smaller projection in Tasks and does not need a folder lookup per task.
func (client *Client) classicTasks(ctx context.Context, ids []string, statuses []int) ([]map[string]json.RawMessage, error) {
	result := []map[string]json.RawMessage{}
	paths := make(map[string]string)
	seen := make(map[string]bool)
	err := client.walkTasks(ctx, func(record json.RawMessage) error {
		var task struct {
			Hash   string          `json:"info_hash"`
			Status int             `json:"status"`
			FileID json.RawMessage `json:"file_id"`
		}
		if json.Unmarshal(record, &task) != nil {
			return ErrResponse
		}
		if len(ids) > 0 && !slices.Contains(ids, task.Hash) || len(statuses) > 0 && !slices.Contains(statuses, task.Status) || seen[task.Hash] {
			return nil
		}
		if !validHash(task.Hash) {
			return ErrResponse
		}
		seen[task.Hash] = true
		id := decimalID(task.FileID)
		path, ok := paths[id]
		if !ok {
			path = "/"
			if id != "" && id != "0" {
				path = client.folderPath(ctx, id)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			paths[id] = path
		}
		var row map[string]json.RawMessage
		if json.Unmarshal(record, &row) != nil || row == nil {
			return ErrResponse
		}
		row["path"], _ = json.Marshal(path)
		result = append(result, row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func decimalID(raw json.RawMessage) string {
	id := strings.Trim(string(raw), `"`)
	if len(id) == 0 || len(id) > 20 || strings.Trim(id, "0123456789") != "" {
		return ""
	}
	return id
}

func (client *Client) folderPath(ctx context.Context, id string) string {
	q := url.Values{"aid": {"1"}, "cid": {id}, "o": {"file_name"}, "asc": {"1"}, "offset": {"0"}, "show_dir": {"1"}, "limit": {"40"}, "format": {"json"}, "natsort": {"1"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://aps.115.com/natsort/files.php?"+q.Encode(), nil)
	if err != nil {
		return "/"
	}
	req.Header.Set("Cookie", client.cookie)
	req.Header.Set("Accept", "application/json")
	var data struct {
		State json.RawMessage
		Path  []struct {
			ID   json.RawMessage `json:"cid"`
			Name string
		}
	}
	if client.readJSON(req, &data) != nil || !successfulState(data.State) {
		return "/"
	}
	var path strings.Builder
	path.WriteString("/")
	for _, part := range data.Path {
		if decimalID(part.ID) == "0" {
			continue
		}
		if part.Name == "" || part.Name == "." || part.Name == ".." || strings.ContainsAny(part.Name, "/\\\x00") {
			return "/"
		}
		path.WriteString(part.Name)
		path.WriteString("/")
	}
	return path.String()
}

// Classic callers may supply a tracker URL which redirects to a magnet.
// Follow those lookups without the 115 cookie; only the resolved magnet (or
// the original ordinary URL when it has no magnet redirect) goes to 115.
func (client *Client) classicAdd(ctx context.Context, link, directory string) (string, error) {
	current := link
	for redirects := 0; redirects <= 5; redirects++ {
		if strings.HasPrefix(current, "magnet:") {
			return client.AddMagnetTo(ctx, current, directory)
		}
		u, err := url.ParseRequestURI(current)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || len(current) > 4096 {
			return "", ErrConfiguration
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, current, nil)
		if err != nil {
			return "", ErrConfiguration
		}
		response, err := client.http.Do(req)
		if err != nil {
			return "", ErrNotSubmitted
		}
		response.Body.Close()
		if response.StatusCode >= 200 && response.StatusCode < 300 && response.Header.Get("Location") == "" {
			return client.addLink(ctx, link, directory)
		}
		if response.StatusCode < 200 || response.StatusCode >= 400 {
			return "", ErrNotSubmitted
		}
		location, err := response.Location()
		if err != nil {
			return "", ErrNotSubmitted
		}
		current = location.String()
	}
	return "", ErrNotSubmitted
}

// Local command only. Cookie and private task data travel on the process pipes.
func ClassicCommand(ctx context.Context, op string, in io.Reader, out io.Writer, transport http.RoundTripper) error {
	var q struct {
		Cookie, Link, Directory, Hash string
		IDs                           []string
		Statuses                      []int
	}
	r := &io.LimitedReader{R: in, N: 1 << 20}
	d := json.NewDecoder(r)
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || r.N == 0 {
		return ErrConfiguration
	}
	client, err := New(q.Cookie, transport)
	if err != nil {
		return err
	}
	var result any = true
	switch op {
	case "check":
		err = client.Check(ctx)
	case "tasks":
		result, err = client.classicTasks(ctx, q.IDs, q.Statuses)
	case "add":
		result, err = client.classicAdd(ctx, q.Link, q.Directory)
	case "delete":
		err = client.Delete(ctx, q.Hash)
	default:
		return ErrConfiguration
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
