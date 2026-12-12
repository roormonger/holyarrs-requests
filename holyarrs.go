package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ask is the part of a HolyArrs request ("ask") the plugin reads.
type ask struct {
	ID      int64     `json:"id"`
	State   string    `json:"state"` // asked, approved, turned_down, available
	TitleID *int64    `json:"title_id"`
	Adding  bool      `json:"adding"`
	Problem string    `json:"problem"`
	Note    string    `json:"note"`
	Step    *askStep  `json:"step"`
	Down    *download `json:"download"`
}

type askStep struct {
	Kind string `json:"kind"`
}

type download struct {
	Phase     string `json:"phase"`
	Downloads int32  `json:"downloads"`
	Size      int64  `json:"size"`
	SizeLeft  *int64 `json:"size_left"`
	ETA       *int64 `json:"eta"` // seconds
}

type askBody struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	Seasons []int32 `json:"seasons,omitempty"`
	FourK   bool    `json:"four_k,omitempty"`
	// Follow puts the title on the key owner's calendar; HolyArrs
	// defaults it to true, which would fill it with other people's requests.
	Follow bool `json:"follow"`
}

// apiError is an error answer from HolyArrs.
type apiError struct {
	Status  int
	Message string
	TitleID int64 // set when the title is already in the library
	Ready   *bool // set when the title is already owned; true: ready to watch
}

func (e *apiError) Error() string {
	return fmt.Sprintf("HolyArrs answered %d: %s", e.Status, e.Message)
}

// permanent says that sending the same call again cannot succeed. Sign-in
// problems, setup problems (HolyArrs answers 409 while a part is off, for
// one), rate limits and server errors can be fixed or pass.
func (e *apiError) permanent() bool {
	return e.Status == http.StatusBadRequest || e.Status == http.StatusNotFound
}

type client struct {
	base, key string
	http      *http.Client
}

func newClient(baseURL, apiKey string) (*client, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("the HolyArrs address must look like http://192.168.1.10:6262")
	}
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("a HolyArrs API key is required")
	}
	return &client{base: base, key: strings.TrimSpace(apiKey), http: &http.Client{
		Timeout: 30 * time.Second,
		// A redirect would turn a POST into a GET and could carry the key
		// to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", c.key)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach HolyArrs: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read HolyArrs answer: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error   string `json:"error"`
			TitleID int64  `json:"title_id"`
			Ready   *bool  `json:"ready"`
		}
		if json.Unmarshal(data, &e) != nil || e.Error == "" {
			e.Error = http.StatusText(resp.StatusCode)
		}
		return &apiError{Status: resp.StatusCode, Message: e.Error, TitleID: e.TitleID, Ready: e.Ready}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.New("the address did not answer like HolyArrs; check the URL")
	}
	return nil
}

// askEnvelope is how HolyArrs wraps the request it made or changed.
type askEnvelope struct {
	Ask ask `json:"ask"`
}

func (c *client) makeAsk(ctx context.Context, body askBody) (ask, error) {
	var out askEnvelope
	err := c.do(ctx, http.MethodPost, "/api/v1/asks", body, &out)
	if err == nil && out.Ask.ID == 0 {
		err = errors.New("HolyArrs accepted the request but did not return it")
	}
	return out.Ask, err
}

func (c *client) approve(ctx context.Context, id int64, note string) (ask, error) {
	var out askEnvelope
	err := c.do(ctx, http.MethodPost, fmt.Sprintf("/api/v1/asks/%d/approve", id), map[string]string{"note": note}, &out)
	return out.Ask, err
}

func (c *client) getAsk(ctx context.Context, id int64) (ask, error) {
	var out ask
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/v1/asks/%d", id), nil, &out)
	return out, err
}

// check confirms the address is a HolyArrs and the key can read requests.
func (c *client) check(ctx context.Context) error {
	var out struct {
		Asks *[]json.RawMessage `json:"asks"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/asks?limit=1", nil, &out); err != nil {
		return err
	}
	if out.Asks == nil {
		return errors.New("the address did not answer like HolyArrs; check the URL")
	}
	return nil
}
