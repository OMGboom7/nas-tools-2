package pikpak

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

func (c *Client) classicActive(ctx context.Context) ([]json.RawMessage, error) {
	rows := []json.RawMessage{}
	err := c.walkTasks(ctx, "PHASE_TYPE_RUNNING,PHASE_TYPE_ERROR", func(t Task, raw json.RawMessage) error {
		if t.Phase == "PHASE_TYPE_RUNNING" || t.Phase == "PHASE_TYPE_ERROR" {
			rows = append(rows, raw)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

type taskStatus struct {
	ID     string `json:"id"`
	Finish bool   `json:"finish"`
}

// Missing tasks cannot be inferred complete from an unrelated file or folder.
func (c *Client) statusByID(ctx context.Context, ids []string) ([]taskStatus, error) {
	result := []taskStatus{}
	if len(ids) == 0 {
		return result, nil
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !ValidID(id) {
			return nil, ErrConfiguration
		}
		wanted[id] = true
	}
	found := make(map[string]bool, len(wanted))
	err := c.walkTasks(ctx, activePhases+",PHASE_TYPE_COMPLETE", func(t Task, _ json.RawMessage) error {
		if wanted[t.ID] {
			found[t.ID] = t.Phase == "PHASE_TYPE_COMPLETE"
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if done, ok := found[id]; ok {
			result = append(result, taskStatus{id, done})
		}
	}
	return result, nil
}

// ClassicCommand is a local process entry point. Account details and private
// task documents are exchanged through pipes, never command arguments or logs.
func ClassicCommand(ctx context.Context, op string, in io.Reader, out io.Writer, transport http.RoundTripper) error {
	var q struct {
		Username, Password, Proxy, Link, Directory string
		IDs                                        []string
	}
	r := &io.LimitedReader{R: in, N: 1 << 20}
	d := json.NewDecoder(r)
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || r.N == 0 {
		return ErrConfiguration
	}
	c, err := New(q.Username, q.Password, q.Proxy, transport)
	if err != nil {
		return err
	}
	var result any = true
	switch op {
	case "check":
		err = c.Check(ctx)
	case "tasks":
		result, err = c.classicActive(ctx)
	case "status":
		result, err = c.statusByID(ctx, q.IDs)
	case "add":
		result, err = c.submitURL(ctx, q.Link, q.Directory)
	default:
		return ErrConfiguration
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
